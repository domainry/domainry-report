package monitoring

import (
	"context"
	"testing"
	"time"

	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-report/internal/monitoringmodel"
)

type persistenceSourceStub struct {
	snapshot monitoringmodel.PersistenceSnapshot
}

func (source persistenceSourceStub) ReportMonitoringSnapshot(context.Context, time.Time) (monitoringmodel.PersistenceSnapshot, error) {
	return source.snapshot, nil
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
