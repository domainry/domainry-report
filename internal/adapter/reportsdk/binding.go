package reportsdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	actioncontract "github.com/domainry/domainry-foundation/action"
	"github.com/domainry/domainry-foundation/modulehttp"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	sdk "github.com/domainry/domainry-report-sdk"
	reportmodel "github.com/domainry/domainry-report-sdk/model"
	"github.com/domainry/domainry-report-sdk/modulehost"
	reportpersistence "github.com/domainry/domainry-report-sdk/persistence"
	reportapplication "github.com/domainry/domainry-report/internal/application/report"
	reportmonitoring "github.com/domainry/domainry-report/internal/monitoring"
)

type Binding struct {
	service            reportapplication.Service
	mu                 sync.RWMutex
	queries            sdk.Queries
	snapshots          sdk.SnapshotCommands
	exports            sdk.Exports
	adapters           []modulehttp.Adapter
	monitoringProvider monitoringmodulehost.Provider
	monitoringRuntime  *reportmonitoring.RuntimeState
}

func NewBinding(service reportapplication.Service, provider monitoringmodulehost.Provider, runtime *reportmonitoring.RuntimeState) (*Binding, error) {
	return &Binding{service: service, monitoringProvider: provider, monitoringRuntime: runtime}, nil
}

func (b *Binding) MonitoringProvider() monitoringmodulehost.Provider {
	if b == nil {
		return nil
	}
	return b.monitoringProvider
}

func (b *Binding) MonitoringControlExecutor() monitoringmodulehost.ControlExecutor {
	if b == nil {
		return nil
	}
	return b
}

func (b *Binding) ExecuteControl(ctx context.Context, request monitoringcontract.ControlRequest, principal monitoringcontract.ControlPrincipal, idempotencyKey string) (monitoringcontract.ControlReceipt, error) {
	if err := request.Validate(); err != nil || request.Owner != "report" || request.Control != reportmonitoring.ControlRetrySnapshot || request.ResourceType != "report" || request.ResourceID == "" || request.ExpectedRevision != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorDenied, err)
	}
	if err := monitoringcontract.ValidateControlIdempotencyKey(idempotencyKey); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorInvalid, err)
	}
	identity, ok := identitysdk.RequestIdentityFromContext(ctx)
	if !ok || strings.TrimSpace(identity.AccessToken) == "" || !identity.Principal.Known ||
		strings.TrimSpace(identity.Principal.WorkspaceID) != principal.WorkspaceID || strings.TrimSpace(identity.Principal.UserID) != principal.SubjectID ||
		(principal.AuthorizationRevision != "" && strings.TrimSpace(identity.Principal.AuthorizationRevision) != principal.AuthorizationRevision) {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorDenied, nil)
	}
	commands := b.SnapshotCommands()
	if commands == nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, nil)
	}
	snapshot, err := commands.Refresh(ctx, reportmodel.ReportSnapshotRefreshRequest{ReportKey: request.ResourceID, IdempotencyKey: idempotencyKey}, reportmodel.ReportAuthority{AccessToken: identity.AccessToken, RequestID: principal.RequestID})
	if err != nil {
		return monitoringcontract.ControlReceipt{}, reportControlError(err)
	}
	executedAt := time.Now().UTC()
	if parsed, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(snapshot.RefreshedAt)); parseErr == nil {
		executedAt = parsed.UTC()
	}
	digest := sha256.Sum256([]byte(principal.WorkspaceID + "\x00" + request.ResourceID + "\x00" + idempotencyKey))
	receipt := monitoringcontract.ControlReceipt{
		ContractVersion: monitoringcontract.ControlContractVersion, Owner: request.Owner, Control: request.Control,
		ResourceType: request.ResourceType, ResourceID: request.ResourceID, OperationID: "report-snapshot-" + hex.EncodeToString(digest[:]),
		Outcome: "succeeded", ResourceState: strings.TrimSpace(snapshot.Status), ExecutedAt: executedAt,
	}
	if snapshot.FencingToken >= 0 {
		revision := snapshot.FencingToken
		receipt.Revision = &revision
	}
	if err := receipt.ValidateExecutionFor(request); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	return receipt, nil
}

func reportControlError(err error) error {
	var failure *sdk.Error
	if !errors.As(err, &failure) {
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	switch failure.Class {
	case sdk.ErrorClassBadRequest:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorInvalid, err)
	case sdk.ErrorClassForbidden:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorDenied, err)
	case sdk.ErrorClassNotFound:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorNotFound, err)
	case sdk.ErrorClassConflict:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorConflict, err)
	default:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
}

func (*Binding) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ProtocolVersion: sdk.ProtocolVersionV4, Mode: sdk.DeploymentModeModule, Capabilities: []string{
		sdk.CapabilityDefinitionsSync, sdk.CapabilityQueriesExecute, sdk.CapabilitySnapshotsManage, sdk.CapabilityExportsManage, sdk.CapabilityHTTPAdapter,
	}}
}

func (*Binding) Close(context.Context) error { return nil }

func (b *Binding) Definitions() reportpersistence.DefinitionRepository {
	return b.service.Definitions()
}

func (b *Binding) Snapshots() reportpersistence.SnapshotRepository { return b.service.Snapshots() }

// DefinitionRepository preserves repository.Binding compatibility.
func (b *Binding) DefinitionRepository() reportpersistence.DefinitionRepository {
	return b.service.Definitions()
}

func (b *Binding) BindApplicationHost(host modulehost.ApplicationHost) error {
	if host == nil || host.ReportSubjects() == nil || host.ReportObjectSQL() == nil || host.ReportSourceVersions() == nil || host.ReportExecutionAudit() == nil || host.ReportExportAuthorization() == nil || host.ReportSnapshotTerminals() == nil || host.ReportExports() == nil || len(host.ReportCursorSigningKey()) == 0 {
		return fmt.Errorf("Report application host is incomplete")
	}
	definitions := storedDefinitionProvider{repository: b.service.Definitions()}
	queries := reportapplication.NewQueryService(host, definitions, b.service.Snapshots())
	snapshots := reportapplication.NewSnapshotService(queries, b.service.Snapshots(), host.ReportSnapshotTerminals(), host.ReportClock())
	exports := reportapplication.NewExportService(queries, definitions, host.ReportExportAuthorization(), reportmonitoring.WrapExportGateway(host.ReportExports(), b.monitoringRuntime))
	adapter, err := newReportHTTPAdapter(b)
	if err != nil {
		return fmt.Errorf("build Report HTTP adapter: %w", err)
	}
	b.mu.Lock()
	b.queries = queries
	b.snapshots = snapshots
	b.exports = exports
	b.adapters = []modulehttp.Adapter{adapter}
	b.mu.Unlock()
	return nil
}

func (*Binding) AuthorizationActions() ([]actioncontract.ActionDefinition, error) {
	return reportapplication.AuthorizationActions()
}

func (b *Binding) Exports() sdk.Exports {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.exports
}

func (b *Binding) SnapshotCommands() sdk.SnapshotCommands {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.snapshots
}

func (b *Binding) Queries() sdk.Queries {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.queries
}

var _ sdk.Binding = (*Binding)(nil)
var _ sdk.ApplicationHostBinder = (*Binding)(nil)
var _ sdk.ApplicationBinding = (*Binding)(nil)
var _ reportpersistence.Binding = (*Binding)(nil)
var _ actioncontract.Provider = (*Binding)(nil)
var _ interface {
	MonitoringProvider() monitoringmodulehost.Provider
	MonitoringControlExecutor() monitoringmodulehost.ControlExecutor
} = (*Binding)(nil)

var _ monitoringmodulehost.ControlExecutor = (*Binding)(nil)
