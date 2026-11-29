package report

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	reportpersistence "github.com/domainry/domainry-report-sdk/persistence"
)

func TestReportMonitoringSnapshotUsesDurableRefreshLeaseAndTerminalEvidence(t *testing.T) {
	store := openSnapshotTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	claim := func(key string, startedAt, leaseExpiresAt time.Time) reportpersistence.Snapshot {
		t.Helper()
		result, err := store.Claim(t.Context(), reportpersistence.SnapshotBeginRequest{
			WorkspaceID: "workspace-monitoring", ReportKey: "operations", AccessScopeHash: "scope", IdempotencyKey: key,
			StartedAt: startedAt.Format(time.RFC3339Nano), LeaseOwner: "request-" + key, LeaseExpiresAt: leaseExpiresAt.Format(time.RFC3339Nano),
		})
		if err != nil || !result.Acquired() {
			t.Fatalf("claim %s: result=%+v err=%v", key, result, err)
		}
		return result.Snapshot
	}

	claim("live", now.Add(-time.Minute), now.Add(time.Minute))
	claim("expired", now.Add(-10*time.Minute), now.Add(-9*time.Minute))
	failed := claim("failed", now.Add(-2*time.Minute), now.Add(time.Minute))
	if err := store.Fail(t.Context(), reportpersistence.SnapshotFailRequest{WorkspaceID: failed.WorkspaceID, ID: failed.ID, ExpectedStatus: "refreshing", ErrorCode: "snapshot_failed", LeaseOwner: failed.LeaseOwner, FencingToken: failed.FencingToken}); err != nil {
		t.Fatal(err)
	}
	succeeded := claim("succeeded", now.Add(-2*time.Minute), now.Add(time.Minute))
	succeeded.Status = "succeeded"
	succeeded.RefreshedAt = now.Add(-time.Minute).Format(time.RFC3339Nano)
	succeeded.Summary = json.RawMessage(`{"row_count":1,"source_row_count":1}`)
	if err := store.Complete(t.Context(), reportpersistence.SnapshotCompleteRequest{Snapshot: succeeded, ExpectedStatus: "refreshing", LeaseOwner: succeeded.LeaseOwner, FencingToken: succeeded.FencingToken}); err != nil {
		t.Fatal(err)
	}

	snapshot, err := store.ReportMonitoringSnapshot(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.LiveRefreshes != 1 || snapshot.ExpiredRefreshes != 1 || snapshot.FailedRefreshes != 1 || snapshot.Arrivals != 3 || snapshot.Completions != 2 || snapshot.TerminalGood != 1 || snapshot.TerminalBad != 1 || snapshot.TerminalTotal != 2 {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	if delta := snapshot.OldestRecoveryAt.Sub(now.Add(-10 * time.Minute)); delta < -time.Millisecond || delta > time.Millisecond {
		t.Fatal(fmt.Sprintf("oldest=%s delta=%s", snapshot.OldestRecoveryAt, delta))
	}
}
