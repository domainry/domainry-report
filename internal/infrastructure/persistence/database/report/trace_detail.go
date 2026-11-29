package report

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/secrets"
	"github.com/domainry/domainry-foundation/telemetry"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-report/internal/domain/report/service/traceidentity"
	reportschema "github.com/domainry/domainry-report/internal/infrastructure/persistence/database/schema"
)

const (
	reportTraceDetailOwner     = "report"
	reportTraceDetailSpanKind  = "report"
	reportTraceDetailOperation = "report.snapshot.refresh"
)

type reportTraceSnapshot struct {
	SnapshotID, ReportKey, AccessScopeHash string
	Status, SummaryJSON, Watermark         string
	SourceVersionsJSON                     string
	RowCount, SourceRowCount               int64
	StartedAt                              int64
	RefreshedAt, TerminalAt                sql.NullInt64
	ErrorCode                              string
}

// ReportTraceDetail resolves one snapshot selector inside the authenticated
// workspace. Lease ownership, fencing state and idempotency keys never cross
// this Owner boundary.
func (s *ReportSnapshotStore) ReportTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if s == nil || s.host == nil {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
	}
	if err := request.Validate(); err != nil || request.Owner != reportTraceDetailOwner || request.SpanKind != reportTraceDetailSpanKind || request.OperationKey != reportTraceDetailOperation || strings.TrimSpace(request.OwnerExecutionID) == "" || request.Attempt != nil || request.Step != nil {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	if request.ContentReference != traceidentity.ContentReference("snapshot", request.OwnerExecutionID) {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	statement, args, err := query.NewWorkspaceSelectBuilder(s.host.Dialect(), reportschema.SnapshotTableName, principal.WorkspaceID).
		Columns(
			"snapshot_id", "report_key", "access_scope_hash", "status", "summary_json", "watermark", "source_versions_json",
			"row_count", "source_row_count", "started_at", "refreshed_at", "terminal_at", "error_code",
		).
		Where(query.Equal("snapshot_id", request.OwnerExecutionID)).Limit(1).Build()
	if err != nil {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	var row reportTraceSnapshot
	err = s.host.DatabaseFor(ctx).QueryRowContext(ctx, statement, args...).Scan(
		&row.SnapshotID, &row.ReportKey, &row.AccessScopeHash, &row.Status, &row.SummaryJSON, &row.Watermark, &row.SourceVersionsJSON,
		&row.RowCount, &row.SourceRowCount, &row.StartedAt, &row.RefreshedAt, &row.TerminalAt, &row.ErrorCode,
	)
	if err == sql.ErrNoRows {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	if err != nil {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	definition, err := reportTraceDetailSection("definition", "Report definition", map[string]any{
		"report_key": row.ReportKey, "access_scope_hash": row.AccessScopeHash,
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	result, err := reportTraceDetailSection("result", "Snapshot result", map[string]any{
		"status": row.Status, "summary": reportTraceJSON(row.SummaryJSON), "watermark": row.Watermark,
		"source_versions": reportTraceJSON(row.SourceVersionsJSON), "row_count": row.RowCount, "source_row_count": row.SourceRowCount,
		"started_at": reportTraceTime(row.StartedAt), "refreshed_at": reportTraceNullableTime(row.RefreshedAt),
		"terminal_at": reportTraceNullableTime(row.TerminalAt), "error_code": row.ErrorCode,
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, reportTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	return monitoringcontract.TraceDetail{
		ContractVersion: monitoringcontract.TraceDetailContractVersion,
		Owner:           request.Owner, OwnerExecutionID: request.OwnerExecutionID, ContentReference: request.ContentReference,
		SpanKind: request.SpanKind, Title: "Report snapshot refresh", Sections: []monitoringcontract.TraceDetailSection{definition, result},
		Redacted: true, RetrievedAt: time.Now().UTC(),
	}, nil
}

func reportTraceJSON(raw string) any {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}
	}
	var value any
	if json.Unmarshal([]byte(raw), &value) != nil {
		return secrets.RedactText(raw)
	}
	return value
}

func reportTraceTime(value int64) time.Time { return time.UnixMilli(value).UTC() }

func reportTraceNullableTime(value sql.NullInt64) any {
	if !value.Valid {
		return nil
	}
	return reportTraceTime(value.Int64)
}

func reportTraceDetailSection(key, label string, value any) (monitoringcontract.TraceDetailSection, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return monitoringcontract.TraceDetailSection{}, err
	}
	var decoded any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		return monitoringcontract.TraceDetailSection{}, err
	}
	payload, err := json.Marshal(redactReportTraceValue(decoded))
	if err != nil {
		return monitoringcontract.TraceDetailSection{}, err
	}
	originalBytes, truncated := int64(len(payload)), false
	if len(payload) > monitoringcontract.TraceDetailMaxSectionBytes {
		digest := sha256.Sum256(payload)
		payload, err = json.Marshal(map[string]any{
			"truncated": true, "original_bytes": originalBytes, "content_sha256": hex.EncodeToString(digest[:]),
		})
		if err != nil {
			return monitoringcontract.TraceDetailSection{}, err
		}
		truncated = true
	}
	digest := sha256.Sum256(payload)
	return monitoringcontract.TraceDetailSection{
		Key: key, Label: label, MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: payload,
		PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: originalBytes, Truncated: truncated,
		RedactionLabels: []string{"credential", "runtime_trace_context", "lease", "fencing", "idempotency"},
	}, nil
}

func redactReportTraceValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			normalized := strings.ToLower(strings.TrimSpace(key))
			if secrets.IsSensitiveKey(key) || normalized == "lease" || normalized == "lease_owner" || normalized == "lease_expires_at" || normalized == "fencing_token" || normalized == "idempotency_key" || normalized == "traceparent" || normalized == "tracestate" || normalized == "request_id" || normalized == telemetry.AsyncPayloadKey {
				out[key] = secrets.Redacted
				continue
			}
			out[key] = redactReportTraceValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = redactReportTraceValue(item)
		}
		return out
	case string:
		return secrets.RedactText(typed)
	default:
		return value
	}
}

func reportTraceDetailError(code monitoringcontract.TraceDetailErrorCode, err error) error {
	return monitoringcontract.NewTraceDetailError(code, err)
}
