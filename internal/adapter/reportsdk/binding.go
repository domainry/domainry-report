package reportsdk

import (
	"context"
	"fmt"
	"sync"

	actioncontract "github.com/domainry/domainry-foundation/action"
	"github.com/domainry/domainry-foundation/modulehttp"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	sdk "github.com/domainry/domainry-report-sdk"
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
} = (*Binding)(nil)
