package monitoring

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	"github.com/domainry/domainry-report/internal/monitoringmodel"
)

const (
	ownerReport                       = "report"
	capacitySnapshotConcurrency       = "report.snapshot_concurrency"
	queueSnapshotRecovery             = "report.snapshot_recovery"
	dependencyDataExchange            = "report.data_exchange"
	sloExportSubmission               = "report.export_submission"
	sloSnapshotCompletion             = "report.snapshot_completion"
	ControlRetrySnapshot              = "report.retry"
	freshnessSeconds            int64 = 30
)

type PersistenceSource interface {
	ReportMonitoringSnapshot(context.Context, time.Time) (monitoringmodel.PersistenceSnapshot, error)
}

type TraceDetailSource interface {
	ReportTraceDetail(context.Context, monitoringcontract.TraceDetailRequest, monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error)
}

type Sources struct {
	Persistence PersistenceSource
	Runtime     func() monitoringmodel.RuntimeSnapshot
}

type Provider struct {
	sources    Sources
	descriptor monitoringcontract.OwnerDescriptor
	now        func() time.Time
}

func NewProvider(sources Sources) (*Provider, error) {
	if sources.Persistence == nil {
		return nil, fmt.Errorf("Report monitoring persistence source is required")
	}
	descriptor := monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{
		Owner: ownerReport, Module: ownerReport, Service: "domainry-report", Topology: "module", FreshnessSeconds: freshnessSeconds,
		CapacityKeys: []string{capacitySnapshotConcurrency}, QueueKeys: []string{queueSnapshotRecovery},
		DependencyKeys: []string{dependencyDataExchange}, SLOKeys: []string{sloExportSubmission, sloSnapshotCompletion},
		ControlKeys: []string{ControlRetrySnapshot},
	})
	return &Provider{sources: sources, descriptor: descriptor, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (provider *Provider) Descriptor() monitoringcontract.OwnerDescriptor { return provider.descriptor }

func (provider *Provider) ResolveTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if err := request.Validate(); err != nil || request.Owner != ownerReport {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	source, ok := provider.sources.Persistence.(TraceDetailSource)
	if !ok || source == nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
	}
	detail, err := source.ReportTraceDetail(ctx, request, principal)
	if err != nil {
		return monitoringcontract.TraceDetail{}, err
	}
	if err := detail.ValidateFor(request); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	return detail, nil
}

// VerifyControl uses the immutable terminal snapshot receipt committed by the
// Report application service. A succeeded snapshot cannot re-enter Report's
// failed/expired recovery queue, so no second central state store is needed.
func (provider *Provider) VerifyControl(ctx context.Context, request monitoringcontract.ControlRequest, principal monitoringcontract.ControlPrincipal, idempotencyKey string, receipt monitoringcontract.ControlReceipt) (monitoringcontract.ControlVerification, error) {
	if provider == nil || provider.now == nil {
		return monitoringcontract.ControlVerification{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, nil)
	}
	if err := request.Validate(); err != nil || request.Owner != ownerReport || request.Control != ControlRetrySnapshot || request.ResourceType != "report" {
		return monitoringcontract.ControlVerification{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.ControlVerification{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorDenied, err)
	}
	if err := monitoringcontract.ValidateControlIdempotencyKey(idempotencyKey); err != nil {
		return monitoringcontract.ControlVerification{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorInvalid, err)
	}
	if err := receipt.ValidateExecutionFor(request); err != nil {
		return monitoringcontract.ControlVerification{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	identity, ok := identitysdk.RequestIdentityFromContext(ctx)
	if !ok || !identity.Principal.Known || strings.TrimSpace(identity.Principal.WorkspaceID) != principal.WorkspaceID || strings.TrimSpace(identity.Principal.UserID) != principal.SubjectID ||
		(principal.AuthorizationRevision != "" && strings.TrimSpace(identity.Principal.AuthorizationRevision) != principal.AuthorizationRevision) {
		return monitoringcontract.ControlVerification{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorDenied, nil)
	}
	status, queueState := monitoringcontract.ControlVerificationVerified, monitoringcontract.ControlQueueConverged
	if strings.TrimSpace(receipt.ResourceState) != "succeeded" {
		status, queueState = monitoringcontract.ControlVerificationFailed, monitoringcontract.ControlQueueNotConverging
	}
	verification := monitoringcontract.ControlVerification{
		Status: status, ResourceState: strings.TrimSpace(receipt.ResourceState), Revision: receipt.Revision,
		QueueKey: queueSnapshotRecovery, QueueState: queueState, ObservedAt: provider.now().UTC(),
	}
	if err := verification.Validate(); err != nil {
		return monitoringcontract.ControlVerification{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	return verification, nil
}

var _ monitoringmodulehost.ControlVerifier = (*Provider)(nil)

func (provider *Provider) Observe(ctx context.Context) (monitoringcontract.OwnerObservation, error) {
	observedAt := provider.now().UTC()
	persistence, err := provider.sources.Persistence.ReportMonitoringSnapshot(ctx, observedAt)
	if err != nil {
		return monitoringcontract.OwnerObservation{}, err
	}
	runtime := monitoringmodel.RuntimeSnapshot{}
	if provider.sources.Runtime != nil {
		runtime = provider.sources.Runtime()
	}
	observation := monitoringcontract.OwnerObservation{
		Descriptor:   provider.descriptor,
		ObservedAt:   observedAt,
		Capacities:   []monitoringcontract.CapacityObservation{snapshotConcurrency(persistence, observedAt)},
		Queues:       []monitoringcontract.QueueObservation{snapshotRecoveryQueue(persistence, observedAt)},
		Dependencies: []monitoringcontract.DependencyObservation{dataExchangeDependency(runtime, observedAt)},
		SLOInputs:    []monitoringcontract.SLOInput{exportSubmissionSLO(runtime, observedAt), snapshotCompletionSLO(persistence, observedAt)},
		Controls:     []monitoringcontract.ControlDescriptor{{Key: ControlRetrySnapshot, Label: "Retry failed Report snapshot", Effect: "write", Risk: "medium", Permission: "report.snapshots.refresh"}},
	}
	observation.Status = reportStatus(observation)
	return observation.Normalize(), nil
}

func snapshotConcurrency(snapshot monitoringmodel.PersistenceSnapshot, observedAt time.Time) monitoringcontract.CapacityObservation {
	return monitoringcontract.CapacityObservation{
		Key: capacitySnapshotConcurrency, Owner: ownerReport, ResourceKind: "concurrency",
		Meta:    monitoringcontract.AvailableMeta(observedAt, "report_live_snapshot_leases", "refreshes", 0),
		Current: monitoringcontract.Number(float64(snapshot.LiveRefreshes)), State: monitoringcontract.CapacityStateNormal,
		ThresholdProfile: "report.snapshot_concurrency",
	}
}

func snapshotRecoveryQueue(snapshot monitoringmodel.PersistenceSnapshot, observedAt time.Time) monitoringcontract.QueueObservation {
	depth := snapshot.ExpiredRefreshes + snapshot.FailedRefreshes
	windowSeconds := monitoringmodel.ObservationWindow.Seconds()
	arrivalRate := float64(snapshot.Arrivals) / windowSeconds
	completionRate := float64(snapshot.Completions) / windowSeconds
	state := monitoringcontract.QueueStateStable
	if depth > 0 {
		state = monitoringcontract.QueueStateNotConverging
	}
	out := monitoringcontract.QueueObservation{
		Key: queueSnapshotRecovery, Owner: ownerReport,
		Meta:  monitoringcontract.AvailableMeta(observedAt, "report_snapshot_terminal_and_expired_states", "snapshots", int64(windowSeconds)),
		Depth: monitoringcontract.Number(float64(depth)), ArrivalRate: monitoringcontract.Number(arrivalRate), CompletionRate: monitoringcontract.Number(completionRate),
		CapacityKey: capacitySnapshotConcurrency, State: state,
	}
	if !snapshot.OldestRecoveryAt.IsZero() {
		out.OldestAgeSeconds = monitoringcontract.Number(math.Max(observedAt.Sub(snapshot.OldestRecoveryAt).Seconds(), 0))
	}
	return out
}

func dataExchangeDependency(runtime monitoringmodel.RuntimeSnapshot, observedAt time.Time) monitoringcontract.DependencyObservation {
	if !runtime.ExportConfigured {
		return monitoringcontract.DependencyObservation{
			Key: dependencyDataExchange, Owner: ownerReport, Kind: "export_gateway", Required: true,
			Meta: monitoringcontract.NotConfiguredMeta("report_export_gateway", "state"), State: monitoringcontract.DependencyNotConfigured,
		}
	}
	window := runtime.Export.Window
	if window <= 0 {
		window = monitoringmodel.ObservationWindow
	}
	out := monitoringcontract.DependencyObservation{
		Key: dependencyDataExchange, Owner: ownerReport, Kind: "export_gateway", Required: true,
		Meta: monitoringcontract.AvailableMeta(observedAt, "report_export_gateway_calls", "state", int64(window.Seconds())), State: monitoringcontract.DependencyAvailable,
	}
	if runtime.Export.Total > 0 {
		ratio := float64(runtime.Export.Failures) / float64(runtime.Export.Total)
		out.ErrorRatio = monitoringcontract.Number(ratio)
		out.LatencySeconds = monitoringcontract.Number(runtime.Export.LatencyTotal.Seconds() / float64(runtime.Export.Total))
		if ratio > .01 {
			out.State = monitoringcontract.DependencyDegraded
		}
	}
	return out
}

func exportSubmissionSLO(runtime monitoringmodel.RuntimeSnapshot, observedAt time.Time) monitoringcontract.SLOInput {
	if !runtime.ExportConfigured {
		return monitoringcontract.SLOInput{Key: sloExportSubmission, Owner: ownerReport, Meta: monitoringcontract.NotConfiguredMeta("report_export_gateway_calls", "submissions")}
	}
	window := runtime.Export.Window
	if window <= 0 {
		window = monitoringmodel.ObservationWindow
	}
	return monitoringcontract.SLOInput{
		Key: sloExportSubmission, Owner: ownerReport,
		Meta:      monitoringcontract.AvailableMeta(observedAt, "report_export_gateway_calls", "submissions", int64(window.Seconds())),
		Objective: monitoringcontract.Number(.99), Total: monitoringcontract.Number(float64(runtime.Export.Total)),
		Good: monitoringcontract.Number(float64(runtime.Export.Total - runtime.Export.Failures)), Bad: monitoringcontract.Number(float64(runtime.Export.Failures)),
	}
}

func snapshotCompletionSLO(snapshot monitoringmodel.PersistenceSnapshot, observedAt time.Time) monitoringcontract.SLOInput {
	return monitoringcontract.SLOInput{
		Key: sloSnapshotCompletion, Owner: ownerReport,
		Meta:      monitoringcontract.AvailableMeta(observedAt, "report_snapshot_terminal_states", "snapshots", int64(monitoringmodel.ObservationWindow.Seconds())),
		Objective: monitoringcontract.Number(.99), Total: monitoringcontract.Number(float64(snapshot.TerminalTotal)),
		Good: monitoringcontract.Number(float64(snapshot.TerminalGood)), Bad: monitoringcontract.Number(float64(snapshot.TerminalBad)),
	}
}

func reportStatus(observation monitoringcontract.OwnerObservation) monitoringcontract.OwnerStatus {
	status := monitoringcontract.OwnerStatusHealthy
	for _, dependency := range observation.Dependencies {
		if dependency.Required && dependency.State == monitoringcontract.DependencyUnavailable {
			return monitoringcontract.OwnerStatusUnavailable
		}
		if dependency.Required && dependency.State != monitoringcontract.DependencyAvailable && dependency.State != monitoringcontract.DependencyNotConfigured {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	for _, queue := range observation.Queues {
		if queue.State == monitoringcontract.QueueStateGrowing || queue.State == monitoringcontract.QueueStateNotConverging {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	for _, slo := range observation.SLOInputs {
		if slo.Total != nil && slo.Bad != nil && *slo.Total > 0 && *slo.Bad / *slo.Total > .01 {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	return status
}

var _ monitoringmodulehost.Provider = (*Provider)(nil)
var _ monitoringmodulehost.TraceDetailResolver = (*Provider)(nil)
