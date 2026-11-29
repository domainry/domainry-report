package report

import (
	"context"
	"errors"
	"strings"

	"github.com/domainry/domainry-foundation/requestcontext"
	"github.com/domainry/domainry-foundation/telemetry"
	reportpersistence "github.com/domainry/domainry-report-sdk/persistence"
	"github.com/domainry/domainry-report/internal/domain/report/service/traceidentity"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const reportSnapshotRefreshOperation = "report.snapshot.refresh"

func startReportSnapshotTrace(ctx context.Context) (context.Context, trace.Span) {
	return telemetry.StartUseCase(ctx, reportSnapshotRefreshOperation,
		attribute.String("domainry.owner", "report"),
		attribute.String("domainry.module", "report"),
		attribute.String("domainry.operation.key", reportSnapshotRefreshOperation),
		attribute.String("domainry.operation.kind", "execute"),
		attribute.String("domainry.span.kind", "report"),
	)
}

func bindReportSnapshotTrace(ctx context.Context, span trace.Span, claim reportpersistence.SnapshotClaim) context.Context {
	if strings.TrimSpace(claim.Snapshot.SnapshotID) == "" {
		return ctx
	}
	span.SetAttributes(
		attribute.String("domainry.execution_id", claim.Snapshot.SnapshotID),
		attribute.String("domainry.content.reference", traceidentity.ContentReference("snapshot", claim.Snapshot.SnapshotID)),
	)
	return requestcontext.WithOwnerExecutionID(ctx, claim.Snapshot.SnapshotID)
}

func finishReportSnapshotTrace(span trace.Span, claim reportpersistence.SnapshotClaim, err error) {
	if span == nil {
		return
	}
	outcome := string(claim.Disposition)
	if outcome == "" {
		outcome = "error"
	}
	if claim.Acquired() && err == nil {
		outcome = "completed"
	}
	if err != nil {
		code := reportSnapshotTraceErrorCode(err)
		outcome = "error"
		span.SetStatus(codes.Error, code)
		span.SetAttributes(attribute.String("domainry.error.code", code), attribute.String("domainry.error.kind", "report_snapshot_refresh"))
	}
	span.SetAttributes(attribute.String("domainry.outcome", outcome))
	span.End()
}

func reportSnapshotTraceErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "refresh_timeout"
	case errors.Is(err, context.Canceled):
		return "refresh_cancelled"
	default:
		return stableErrorCode(err, "backend.report.snapshot_refresh_failed")
	}
}
