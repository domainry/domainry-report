package report

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/domainry/domainry-orm/query"
	reportschema "github.com/domainry/domainry-report/internal/infrastructure/persistence/database/schema"
	"github.com/domainry/domainry-report/internal/monitoringmodel"
)

// ReportMonitoringSnapshot aggregates installation-level, low-cardinality
// facts exclusively from Report-owned snapshot state. Data Exchange is the
// authoritative source for export jobs, execution concurrency, and artifacts.
func (s *ReportSnapshotStore) ReportMonitoringSnapshot(ctx context.Context, now time.Time) (monitoringmodel.PersistenceSnapshot, error) {
	if s == nil || s.host == nil || s.host.Database() == nil {
		return monitoringmodel.PersistenceSnapshot{}, fmt.Errorf("Report monitoring store is unavailable")
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowMillis := now.UnixMilli()
	windowStart := now.Add(-monitoringmodel.ObservationWindow).UnixMilli()
	refreshing := query.Equal("status", "refreshing")
	live := query.And(refreshing, query.GreaterThan("lease_expires_at", nowMillis))
	expired := query.And(refreshing, query.LessThanOrEqual("lease_expires_at", nowMillis))
	failed := query.Equal("status", "failed")
	recovery := query.Or(expired, failed)
	arrived := query.GreaterThanOrEqual("started_at", windowStart)
	terminal := query.GreaterThanOrEqual("terminal_at", windowStart)
	good := query.And(query.Equal("status", "succeeded"), terminal)
	bad := query.And(failed, terminal)
	one, zero := int64(1), int64(0)
	count := func(predicate query.Predicate) query.Expression {
		return query.Coalesce(query.Sum(query.CaseWhen(predicate, one).Else(zero)), query.Value(zero))
	}
	statement, args, err := query.NewSelectBuilder(s.host.Dialect(), reportschema.SnapshotTableName).Projections(
		query.Project(count(live)), query.Project(count(expired)), query.Project(count(failed)),
		query.Project(count(arrived)), query.Project(count(terminal)), query.Project(count(good)), query.Project(count(bad)),
		query.Project(query.Min(query.CaseWhen(recovery, query.Column("started_at")))),
	).Build()
	if err != nil {
		return monitoringmodel.PersistenceSnapshot{}, err
	}
	var snapshot monitoringmodel.PersistenceSnapshot
	var oldest sql.NullInt64
	if err = s.host.Database().QueryRowContext(ctx, statement, args...).Scan(
		&snapshot.LiveRefreshes, &snapshot.ExpiredRefreshes, &snapshot.FailedRefreshes,
		&snapshot.Arrivals, &snapshot.Completions, &snapshot.TerminalGood, &snapshot.TerminalBad, &oldest,
	); err != nil {
		return monitoringmodel.PersistenceSnapshot{}, fmt.Errorf("aggregate Report snapshot monitoring: %w", err)
	}
	snapshot.ObservedAt = now
	snapshot.TerminalTotal = snapshot.TerminalGood + snapshot.TerminalBad
	if oldest.Valid {
		snapshot.OldestRecoveryAt = time.UnixMilli(oldest.Int64).UTC()
	}
	return snapshot, nil
}
