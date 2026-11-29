package report

import (
	"testing"
	"time"

	reportmodel "github.com/domainry/domainry-report-sdk/model"
	reportpersistence "github.com/domainry/domainry-report-sdk/persistence"
	"github.com/domainry/domainry-report/internal/domain/report/service/traceidentity"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestSnapshotRefreshTracePublishesDurableSafeSelector(t *testing.T) {
	previous := otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		_ = provider.Shutdown(t.Context())
		otel.SetTracerProvider(previous)
	})

	report := applicationTestReport(true)
	subject := applicationTestSubject()
	versions := &applicationTestVersions{version: "version-1"}
	executor := &applicationTestObjectSQL{}
	queries := &QueryService{subjects: applicationTestSubjects{subject: subject}, definitions: applicationTestDefinitions{reports: []reportmodel.ReportSchema{report}}, objectSQL: executor, sourceVersions: versions, cursorKey: []byte("report-test-cursor-key"), clock: time.Now}
	accessScopeHash := reportSnapshotAccessScopeHash(subject, reportDataPermissionKeys(report))
	const snapshotID = "rptsnap_0123456789abcdef0123456789abcdef"
	store := &applicationTestSnapshotStore{claim: reportpersistence.SnapshotClaim{Disposition: reportpersistence.SnapshotClaimAcquired, Snapshot: reportpersistence.Snapshot{ID: 1, SnapshotID: snapshotID, WorkspaceID: "workspace-1", ReportKey: report.Key, AccessScopeHash: accessScopeHash, IdempotencyKey: "refresh-1", Status: "refreshing", StartedAt: "2026-01-01T00:00:00Z", FencingToken: 7}}}
	terminals := &applicationTestTerminals{}
	result, err := NewSnapshotService(queries, store, terminals, func() time.Time { return time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC) }).Refresh(t.Context(), reportmodel.ReportSnapshotRefreshRequest{ReportKey: report.Key, IdempotencyKey: "refresh-1"}, reportmodel.ReportAuthority{AccessToken: "token"})
	if err != nil || result.Status != "succeeded" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	ended := recorder.Ended()
	if len(ended) != 1 || ended[0].Name() != reportSnapshotRefreshOperation {
		t.Fatalf("spans=%+v", ended)
	}
	attributes := map[string]any{}
	for _, item := range ended[0].Attributes() {
		attributes[string(item.Key)] = item.Value.AsInterface()
	}
	want := map[string]any{
		"domainry.owner": "report", "domainry.module": "report", "domainry.operation.key": reportSnapshotRefreshOperation,
		"domainry.operation.kind": "execute", "domainry.span.kind": "report", "domainry.execution_id": snapshotID,
		"domainry.content.reference": traceidentity.ContentReference("snapshot", snapshotID), "domainry.outcome": "completed",
	}
	for key, expected := range want {
		if attributes[key] != expected {
			t.Fatalf("attribute %s=%v want=%v; all=%v", key, attributes[key], expected, attributes)
		}
	}
	for _, forbidden := range []string{"summary", "password", "idempotency", "lease", "fencing"} {
		if _, exists := attributes[forbidden]; exists {
			t.Fatalf("sensitive attribute %q escaped: %v", forbidden, attributes)
		}
	}
}
