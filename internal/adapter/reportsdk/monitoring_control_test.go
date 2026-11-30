package reportsdk

import (
	"context"
	"testing"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	sdk "github.com/domainry/domainry-report-sdk"
	reportmodel "github.com/domainry/domainry-report-sdk/model"
	reportmonitoring "github.com/domainry/domainry-report/internal/monitoring"
)

type monitoringSnapshotCommands struct {
	calls     int
	request   reportmodel.ReportSnapshotRefreshRequest
	authority reportmodel.ReportAuthority
	err       error
}

func (commands *monitoringSnapshotCommands) Refresh(_ context.Context, request reportmodel.ReportSnapshotRefreshRequest, authority reportmodel.ReportAuthority) (reportmodel.ReportSnapshot, error) {
	commands.calls++
	commands.request, commands.authority = request, authority
	if commands.err != nil {
		return reportmodel.ReportSnapshot{}, commands.err
	}
	return reportmodel.ReportSnapshot{SnapshotID: "snapshot-1", ReportKey: request.ReportKey, IdempotencyKey: request.IdempotencyKey, Status: "succeeded", RefreshedAt: time.Now().UTC().Format(time.RFC3339Nano), FencingToken: 2}, nil
}

func TestMonitoringControlUsesAuthenticatedReportApplicationService(t *testing.T) {
	commands := &monitoringSnapshotCommands{}
	binding := &Binding{snapshots: commands}
	identityPrincipal := identitysdk.Principal{Known: true, WorkspaceID: "workspace", UserID: "operator", AuthorizationRevision: "revision-1"}
	ctx := identitysdk.WithRequestIdentity(t.Context(), identitysdk.RequestIdentity{AccessToken: "browser-token", Principal: identityPrincipal})
	request := monitoringcontract.ControlRequest{
		ContractVersion: monitoringcontract.ControlContractVersion, Owner: "report", Control: reportmonitoring.ControlRetrySnapshot,
		ResourceType: "report", ResourceID: "sales-summary", Reason: "Recover failed snapshot",
	}
	principal := monitoringcontract.ControlPrincipal{WorkspaceID: "workspace", SubjectID: "operator", AuthorizationRevision: "revision-1", RequestID: "request-1"}
	receipt, err := binding.ExecuteControl(ctx, request, principal, "control-1")
	if err != nil {
		t.Fatal(err)
	}
	if commands.calls != 1 || commands.request.ReportKey != "sales-summary" || commands.request.IdempotencyKey != "control-1" || commands.authority.AccessToken != "browser-token" || commands.authority.RequestID != "request-1" {
		t.Fatalf("commands=%+v", commands)
	}
	if receipt.OperationID == "" || receipt.ResourceState != "succeeded" || receipt.Revision == nil || *receipt.Revision != 2 || receipt.ValidateExecutionFor(request) != nil {
		t.Fatalf("receipt=%+v", receipt)
	}

	denied := principal
	denied.SubjectID = "other"
	if _, err := binding.ExecuteControl(ctx, request, denied, "control-2"); monitoringcontract.ControlErrorCodeOf(err) != monitoringcontract.ControlErrorDenied || commands.calls != 1 {
		t.Fatalf("mismatched principal err=%v calls=%d", err, commands.calls)
	}
}

func TestMonitoringControlMapsOwnerFailuresWithoutLeakingPolicy(t *testing.T) {
	commands := &monitoringSnapshotCommands{err: &sdk.Error{Class: sdk.ErrorClassConflict, Code: "backend.report.snapshot_fence_rejected"}}
	binding := &Binding{snapshots: commands}
	ctx := identitysdk.WithRequestIdentity(t.Context(), identitysdk.RequestIdentity{AccessToken: "browser-token", Principal: identitysdk.Principal{Known: true, WorkspaceID: "workspace", UserID: "operator"}})
	request := monitoringcontract.ControlRequest{ContractVersion: monitoringcontract.ControlContractVersion, Owner: "report", Control: reportmonitoring.ControlRetrySnapshot, ResourceType: "report", ResourceID: "sales", Reason: "Recover failed snapshot"}
	principal := monitoringcontract.ControlPrincipal{WorkspaceID: "workspace", SubjectID: "operator", RequestID: "request-1"}
	if _, err := binding.ExecuteControl(ctx, request, principal, "control-1"); monitoringcontract.ControlErrorCodeOf(err) != monitoringcontract.ControlErrorConflict {
		t.Fatalf("mapped error=%v", err)
	}
}

var _ sdk.SnapshotCommands = (*monitoringSnapshotCommands)(nil)
