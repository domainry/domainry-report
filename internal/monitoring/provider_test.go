package monitoring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-report/internal/monitoringmodel"
)

type persistenceSourceStub struct {
	snapshot monitoringmodel.PersistenceSnapshot
}

func (source persistenceSourceStub) ReportMonitoringSnapshot(context.Context, time.Time) (monitoringmodel.PersistenceSnapshot, error) {
	return source.snapshot, nil
}

type traceDetailPersistenceSourceStub struct {
	persistenceSourceStub
	request   monitoringcontract.TraceDetailRequest
	principal monitoringcontract.TraceDetailPrincipal
}

func (source *traceDetailPersistenceSourceStub) ReportTraceDetail(_ context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	source.request, source.principal = request, principal
	content := json.RawMessage(`{"status":"succeeded"}`)
	digest := sha256.Sum256(content)
	return monitoringcontract.TraceDetail{
		ContractVersion: monitoringcontract.TraceDetailContractVersion,
		Owner:           request.Owner, OwnerExecutionID: request.OwnerExecutionID, ContentReference: request.ContentReference,
		SpanKind: request.SpanKind, Title: "Report snapshot refresh", Redacted: true, RetrievedAt: time.Now().UTC(),
		Sections: []monitoringcontract.TraceDetailSection{{
			Key: "state", Label: "State", MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: content,
			PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: int64(len(content)),
		}},
	}, nil
}

func TestProviderPublishesOnlyReportOwnedSnapshotFactsAndExportBoundary(t *testing.T) {
	now := time.Date(2026, time.November, 30, 10, 0, 0, 0, time.UTC)
	provider, err := NewProvider(Sources{
		Persistence: persistenceSourceStub{snapshot: monitoringmodel.PersistenceSnapshot{
			LiveRefreshes: 3, ExpiredRefreshes: 1, FailedRefreshes: 2,
			OldestRecoveryAt: now.Add(-10 * time.Minute), Arrivals: 8, Completions: 7,
			TerminalTotal: 7, TerminalGood: 6, TerminalBad: 1,
		}},
		Runtime: func() monitoringmodel.RuntimeSnapshot {
			return monitoringmodel.RuntimeSnapshot{ExportConfigured: true, Export: monitoringmodel.ExportSnapshot{
				Window: monitoringmodel.ObservationWindow, Total: 10, Failures: 2, LatencyTotal: 20 * time.Second,
			}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	provider.now = func() time.Time { return now }
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if observation.Descriptor.Owner != "report" || len(observation.Capacities) != 1 || observation.Capacities[0].Key != capacitySnapshotConcurrency || value(observation.Capacities[0].Current) != 3 {
		t.Fatalf("capacity=%+v", observation.Capacities)
	}
	if len(observation.Queues) != 1 || observation.Queues[0].Key != queueSnapshotRecovery || value(observation.Queues[0].Depth) != 3 || value(observation.Queues[0].OldestAgeSeconds) != 600 || observation.Queues[0].State != monitoringcontract.QueueStateNotConverging {
		t.Fatalf("queue=%+v", observation.Queues)
	}
	if len(observation.Dependencies) != 1 || observation.Dependencies[0].Key != dependencyDataExchange || observation.Dependencies[0].State != monitoringcontract.DependencyDegraded || value(observation.Dependencies[0].ErrorRatio) != .2 || value(observation.Dependencies[0].LatencySeconds) != 2 {
		t.Fatalf("dependencies=%+v", observation.Dependencies)
	}
	if observation.Status != monitoringcontract.OwnerStatusDegraded {
		t.Fatalf("status=%s", observation.Status)
	}
	for _, forbidden := range []string{"report.export", "report.artifact_storage"} {
		if contains(observation.Descriptor.QueueKeys, forbidden) || contains(observation.Descriptor.CapacityKeys, forbidden) {
			t.Fatalf("Data Exchange-owned signal %q leaked into Report descriptor", forbidden)
		}
	}
}

func TestProviderMarksUnboundExportGatewayNotConfigured(t *testing.T) {
	provider, err := NewProvider(Sources{Persistence: persistenceSourceStub{}})
	if err != nil {
		t.Fatal(err)
	}
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if observation.Dependencies[0].State != monitoringcontract.DependencyNotConfigured || observation.SLOInputs[0].Meta.Availability != monitoringcontract.AvailabilityNotConfigured {
		t.Fatalf("observation=%+v", observation)
	}
}

func TestProviderRoutesTraceDetailOnlyToReportSource(t *testing.T) {
	source := &traceDetailPersistenceSourceStub{}
	provider, err := NewProvider(Sources{Persistence: source})
	if err != nil {
		t.Fatal(err)
	}
	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: ownerReport, OwnerExecutionID: "rptsnap-1",
		ContentReference: "snapshot:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		SpanKind:         "report", OperationKey: "report.snapshot.refresh",
	}
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace-a", SubjectID: "operator", RequestID: "0123456789abcdef0123456789abcdef"}
	detail, err := provider.ResolveTraceDetail(t.Context(), request, principal)
	if err != nil || detail.OwnerExecutionID != request.OwnerExecutionID {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	if source.request != request || source.principal != principal {
		t.Fatalf("source request=%+v principal=%+v", source.request, source.principal)
	}
	request.Owner = "data_exchange"
	if _, err = provider.ResolveTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorInvalid {
		t.Fatalf("foreign owner err=%v", err)
	}
}

func TestProviderVerifiesCommittedSnapshotAndRecoveryQueue(t *testing.T) {
	now := time.Date(2026, time.November, 30, 11, 0, 0, 0, time.UTC)
	provider, err := NewProvider(Sources{Persistence: persistenceSourceStub{}})
	if err != nil {
		t.Fatal(err)
	}
	provider.now = func() time.Time { return now }
	principal := monitoringcontract.ControlPrincipal{WorkspaceID: "workspace-a", SubjectID: "operator", AuthorizationRevision: "revision-1", RequestID: "request-1"}
	ctx := identitysdk.WithRequestIdentity(t.Context(), identitysdk.RequestIdentity{Principal: identitysdk.Principal{Known: true, WorkspaceID: principal.WorkspaceID, UserID: principal.SubjectID, AuthorizationRevision: principal.AuthorizationRevision}})
	request := monitoringcontract.ControlRequest{ContractVersion: monitoringcontract.ControlContractVersion, Owner: ownerReport, Control: ControlRetrySnapshot, ResourceType: "report", ResourceID: "sales", Reason: "Recover failed snapshot"}
	revision := int64(3)
	receipt := monitoringcontract.ControlReceipt{ContractVersion: monitoringcontract.ControlContractVersion, Owner: request.Owner, Control: request.Control, ResourceType: request.ResourceType, ResourceID: request.ResourceID, OperationID: "operation-1", Outcome: "succeeded", ResourceState: "succeeded", Revision: &revision, ExecutedAt: now.Add(-time.Second)}
	verification, err := provider.VerifyControl(ctx, request, principal, "control-1", receipt)
	if err != nil || verification.Status != monitoringcontract.ControlVerificationVerified || verification.QueueKey != queueSnapshotRecovery || verification.QueueState != monitoringcontract.ControlQueueConverged || verification.ResourceState != "succeeded" || verification.ObservedAt != now {
		t.Fatalf("verification=%+v err=%v", verification, err)
	}
}

func value(number *float64) float64 {
	if number == nil {
		return -1
	}
	return *number
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
