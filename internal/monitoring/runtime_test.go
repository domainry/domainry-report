package monitoring

import (
	"context"
	"errors"
	"testing"
	"time"

	reportmodel "github.com/domainry/domainry-report-sdk/model"
	"github.com/domainry/domainry-report-sdk/modulehost"
)

type exportGatewayStub struct{ err error }

func (gateway exportGatewayStub) PrepareReportExport(context.Context, reportmodel.ReportExportPrepareRequest, reportmodel.ReportSchema, reportmodel.ReportExportControlSchema, reportmodel.ReportSubject) (reportmodel.ReportExportJob, error) {
	return reportmodel.ReportExportJob{}, gateway.err
}

type exportDeliveryGatewayStub struct{ exportGatewayStub }

func (gateway exportDeliveryGatewayStub) PrepareReportExportDelivery(context.Context, reportmodel.ReportExportPrepareRequest, reportmodel.ReportSchema, reportmodel.ReportExportControlSchema, reportmodel.ReportSubject) (reportmodel.ReportExportPreparation, error) {
	return reportmodel.ReportExportPreparation{}, gateway.err
}

func TestWrapExportGatewayRecordsCallsAndPreservesOptionalDelivery(t *testing.T) {
	runtime := NewRuntimeState()
	async := WrapExportGateway(exportGatewayStub{err: errors.New("submission failed")}, runtime)
	if _, ok := async.(modulehost.ExportDeliveryGateway); ok {
		t.Fatal("monitoring added optional delivery support to an async-only gateway")
	}
	_, _ = async.PrepareReportExport(t.Context(), reportmodel.ReportExportPrepareRequest{}, reportmodel.ReportSchema{}, reportmodel.ReportExportControlSchema{}, reportmodel.ReportSubject{})
	snapshot := runtime.Snapshot(time.Now().UTC())
	if !snapshot.ExportConfigured || snapshot.Export.Total != 1 || snapshot.Export.Failures != 1 {
		t.Fatalf("snapshot=%+v", snapshot)
	}

	deliveryRuntime := NewRuntimeState()
	delivery := WrapExportGateway(exportDeliveryGatewayStub{}, deliveryRuntime)
	deliveryGateway, ok := delivery.(modulehost.ExportDeliveryGateway)
	if !ok {
		t.Fatal("delivery gateway support was lost")
	}
	_, _ = deliveryGateway.PrepareReportExportDelivery(t.Context(), reportmodel.ReportExportPrepareRequest{}, reportmodel.ReportSchema{}, reportmodel.ReportExportControlSchema{}, reportmodel.ReportSubject{})
	deliverySnapshot := deliveryRuntime.Snapshot(time.Now().UTC())
	if deliverySnapshot.Export.Total != 1 || deliverySnapshot.Export.Failures != 0 {
		t.Fatalf("delivery snapshot=%+v", deliverySnapshot)
	}
}
