package monitoring

import (
	"context"
	"sync"
	"time"

	reportmodel "github.com/domainry/domainry-report-sdk/model"
	"github.com/domainry/domainry-report-sdk/modulehost"
	"github.com/domainry/domainry-report/internal/monitoringmodel"
)

type exportBucket struct {
	minute       int64
	total        int64
	failures     int64
	latencyNanos int64
}

// RuntimeState records only bounded, low-cardinality evidence for calls that
// actually cross Report's ExportGateway boundary into Data Exchange.
type RuntimeState struct {
	mu               sync.Mutex
	exportConfigured bool
	buckets          [6]exportBucket
}

func NewRuntimeState() *RuntimeState { return &RuntimeState{} }

func (state *RuntimeState) SetExportConfigured(configured bool) {
	if state == nil {
		return
	}
	state.mu.Lock()
	state.exportConfigured = configured
	state.mu.Unlock()
}

func (state *RuntimeState) RecordExportCall(duration time.Duration, err error) {
	if state == nil {
		return
	}
	now := time.Now().UTC()
	minute := now.Unix() / 60
	index := int(minute % int64(len(state.buckets)))
	state.mu.Lock()
	bucket := &state.buckets[index]
	if bucket.minute != minute {
		*bucket = exportBucket{minute: minute}
	}
	bucket.total++
	bucket.latencyNanos += duration.Nanoseconds()
	if err != nil {
		bucket.failures++
	}
	state.mu.Unlock()
}

func (state *RuntimeState) Snapshot(now time.Time) monitoringmodel.RuntimeSnapshot {
	if state == nil {
		return monitoringmodel.RuntimeSnapshot{}
	}
	cutoffMinute := now.UTC().Add(-monitoringmodel.ObservationWindow).Unix() / 60
	state.mu.Lock()
	defer state.mu.Unlock()
	out := monitoringmodel.RuntimeSnapshot{
		ExportConfigured: state.exportConfigured,
		Export:           monitoringmodel.ExportSnapshot{Window: monitoringmodel.ObservationWindow},
	}
	for _, bucket := range state.buckets {
		if bucket.minute < cutoffMinute {
			continue
		}
		out.Export.Total += bucket.total
		out.Export.Failures += bucket.failures
		out.Export.LatencyTotal += time.Duration(bucket.latencyNanos)
	}
	return out
}

// WrapExportGateway preserves the optional delivery interface exactly. A host
// that only supports asynchronous submission must not accidentally appear to
// support bounded in-request delivery merely because monitoring was enabled.
func WrapExportGateway(delegate modulehost.ExportGateway, runtime *RuntimeState) modulehost.ExportGateway {
	if delegate == nil {
		if runtime != nil {
			runtime.SetExportConfigured(false)
		}
		return nil
	}
	if runtime != nil {
		runtime.SetExportConfigured(true)
	}
	base := monitoredExportGateway{delegate: delegate, runtime: runtime}
	if delivery, ok := delegate.(modulehost.ExportDeliveryGateway); ok {
		return monitoredExportDeliveryGateway{monitoredExportGateway: base, delivery: delivery}
	}
	return base
}

type monitoredExportGateway struct {
	delegate modulehost.ExportGateway
	runtime  *RuntimeState
}

func (gateway monitoredExportGateway) PrepareReportExport(ctx context.Context, request reportmodel.ReportExportPrepareRequest, report reportmodel.ReportSchema, control reportmodel.ReportExportControlSchema, subject reportmodel.ReportSubject) (reportmodel.ReportExportJob, error) {
	startedAt := time.Now()
	result, err := gateway.delegate.PrepareReportExport(ctx, request, report, control, subject)
	if gateway.runtime != nil {
		gateway.runtime.RecordExportCall(time.Since(startedAt), err)
	}
	return result, err
}

type monitoredExportDeliveryGateway struct {
	monitoredExportGateway
	delivery modulehost.ExportDeliveryGateway
}

func (gateway monitoredExportDeliveryGateway) PrepareReportExportDelivery(ctx context.Context, request reportmodel.ReportExportPrepareRequest, report reportmodel.ReportSchema, control reportmodel.ReportExportControlSchema, subject reportmodel.ReportSubject) (reportmodel.ReportExportPreparation, error) {
	startedAt := time.Now()
	result, err := gateway.delivery.PrepareReportExportDelivery(ctx, request, report, control, subject)
	if gateway.runtime != nil {
		gateway.runtime.RecordExportCall(time.Since(startedAt), err)
	}
	return result, err
}

var _ modulehost.ExportGateway = monitoredExportGateway{}
var _ modulehost.ExportDeliveryGateway = monitoredExportDeliveryGateway{}
