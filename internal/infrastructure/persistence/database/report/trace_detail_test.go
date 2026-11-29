package report

import (
	"encoding/json"
	"strings"
	"testing"

	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	reportpersistence "github.com/domainry/domainry-report-sdk/persistence"
	"github.com/domainry/domainry-report/internal/domain/report/service/traceidentity"
)

func TestReportTraceDetailIsWorkspaceScopedRedactedAndBounded(t *testing.T) {
	store := openSnapshotTestStore(t)
	begin := reportpersistence.SnapshotBeginRequest{
		WorkspaceID: "workspace-a", ReportKey: "sales", AccessScopeHash: "scope-hash", IdempotencyKey: "secret-idempotency",
		StartedAt: "2026-11-30T10:00:00Z", LeaseOwner: "lease-secret", LeaseExpiresAt: "2026-11-30T10:02:00Z",
	}
	claim, err := store.Claim(t.Context(), begin)
	if err != nil || !claim.Acquired() {
		t.Fatalf("claim=%+v err=%v", claim, err)
	}
	snapshot := claim.Snapshot
	snapshot.Status = "succeeded"
	snapshot.RefreshedAt = "2026-11-30T10:01:00Z"
	snapshot.Watermark = "watermark-1"
	snapshot.SourceVersions = map[string]string{"sales": "v1"}
	snapshot.Summary = json.RawMessage(`{"row_count":1,"source_row_count":2,"rows":[{"dimensions":{"customer":"acme"},"measures":{"password":"password-value","authorization":"Bearer secret-token"}}]}`)
	if err = store.Complete(t.Context(), reportpersistence.SnapshotCompleteRequest{Snapshot: snapshot, ExpectedStatus: "refreshing", LeaseOwner: snapshot.LeaseOwner, FencingToken: snapshot.FencingToken}); err != nil {
		t.Fatal(err)
	}
	selector := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion,
		Owner:           "report", OwnerExecutionID: snapshot.SnapshotID,
		ContentReference: traceidentity.ContentReference("snapshot", snapshot.SnapshotID),
		SpanKind:         "report", OperationKey: "report.snapshot.refresh",
	}
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace-a", SubjectID: "operator", RequestID: strings.Repeat("a", 32)}
	detail, err := store.ReportTraceDetail(t.Context(), selector, principal)
	if err != nil {
		t.Fatal(err)
	}
	if err = detail.ValidateFor(selector); err != nil {
		t.Fatalf("invalid detail: %v\n%+v", err, detail)
	}
	encoded, _ := json.Marshal(detail)
	text := string(encoded)
	for _, forbidden := range []string{"password-value", "secret-token", "secret-idempotency", "lease-secret", "fencing_token"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("sensitive/internal value %q escaped into detail: %s", forbidden, text)
		}
	}
	for _, expected := range []string{"acme", "watermark-1", "scope-hash", `"row_count":1`, `"source_row_count":2`} {
		if !strings.Contains(text, expected) {
			t.Fatalf("authorized snapshot evidence %q missing: %s", expected, text)
		}
	}
	foreign := principal
	foreign.WorkspaceID = "workspace-b"
	if _, err = store.ReportTraceDetail(t.Context(), selector, foreign); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("cross-workspace lookup err=%v", err)
	}
	selector.ContentReference = traceidentity.ContentReference("snapshot", "invented")
	if _, err = store.ReportTraceDetail(t.Context(), selector, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("invented reference err=%v", err)
	}

	section, err := reportTraceDetailSection("result", "Result", map[string]any{"payload": strings.Repeat("x", monitoringcontract.TraceDetailMaxSectionBytes+1)})
	if err != nil || !section.Truncated || section.Validate() != nil {
		t.Fatalf("bounded section=%+v err=%v", section, err)
	}
}
