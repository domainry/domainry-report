# domainry-report

Agent-facing question index and source-owned guides: [`capability/agent/index.json`](capability/agent/index.json).

Source-owned Report module for HTTP delivery, query and Object SQL use cases,
governed export entrypoints, definition synchronization, and snapshot
orchestration/persistence.

## Layout

- `internal/application/report`: deployment-neutral use-case composition
- `internal/domain/report`: Report repository ports and Object SQL/export policy
- `internal/adapter/reportsdk`: Report SDK binding and Report-owned Foundation `modulehttp.Adapter`
- `internal/assembly/module`: embedded-module composition
- `internal/infrastructure/persistence/database`: Report stores, migrations, and schema DDL
- `module`: thin public embedded-module facade
- public Report contracts and ObjectSQL helpers live only in `domainry-report-sdk`

Report is embedded through `domainry-report-sdk/modulehost.ApplicationHost`.
The host owns database/transaction selection, dialect, migration locking,
authenticated subject resolution, authorized record/SQL access, shared audit,
and cross-owner transaction adapters. Report owns four public product HTTP
operations—the summary query, Object SQL query, snapshot refresh, and governed
export preparation endpoints—together with their typed route/governance
contracts, authorization decisions, Object SQL rules, stable
pagination, snapshot consistency, and export-entrypoint semantics. Once an
export is submitted, Data Exchange owns its job, cancellation, artifact, and
download lifecycle through the canonical `/data-exchange/jobs/*` adapter;
Report does not publish parallel `/report-exports/*` aliases. The asynchronous
provider resolves and authorizes current definitions through Report's
`Exports.ResolveExecution`, executes pages through `Exports.ReadPage`, and
checks watermarks through `Exports.SourceVersion`; Runtime's schema projection
and host-side code are not a second online definition or execution engine.

Runtime mounts Report's Adapter and supplies host adapters; it must not copy
Report handlers, route contracts, endpoint policies, or application/domain
orchestration. This repository does not currently expose a standalone SaaS
server, so adding empty `cmd`, `assembly/saas`, or dialect directories would
imply a deployment mode that is not implemented.

## Monitoring ownership

The embedded binding exposes a typed Monitoring v2 Provider to Runtime. Report
publishes only facts it owns:

- `report.snapshot_concurrency`: current non-expired `refreshing` snapshot
  leases. The current code has no shared refresh admission limit, so the
  Provider does not invent a configured limit from HTTP concurrency or lease
  duration.
- `report.snapshot_recovery`: failed snapshots plus expired refresh leases,
  including oldest age and five-minute arrival/completion rates.
- `report.snapshot_completion`: five-minute succeeded/failed terminal outcome
  SLO input. `_report_snapshots.terminal_at` is the authoritative terminal
  timestamp for both outcomes.
- `report.data_exchange` and `report.export_submission`: actual calls across
  the Report `ExportGateway`, with a bounded five-minute error and latency
  window.

Export jobs, export execution concurrency, durable chunk bytes, completed
artifacts, and final export completion remain exclusively owned by Data
Exchange and are visible through `data_exchange.job`,
`data_exchange.execution_concurrency`, `data_exchange.artifact_storage`, and
`data_exchange.job_completion`. Report deliberately does not duplicate those
signals under `report.*`: doing so would create two owners and contradictory
capacity/queue alerts for the same durable work.

## Verification

```sh
go test ./...
go test -race ./module ./internal/application/report ./internal/infrastructure/persistence/database/report
```

Until the protocol-v3 Report SDK changes are released under a module tag,
standalone `GOWORK=off` verification must use the release consumer's temporary
module/proxy flow. The repository intentionally does not add a local `replace`.
CI composes a temporary workspace from the exact protocol-v3 SDK and shared
contract source commits, then runs the full suite, the public Module/host-
database lifecycle, the persistence gate, and the race-sensitive application
boundaries. The temporary workspace can be removed once compatible Report SDK,
Foundation, Identity SDK, Notification SDK, and ORM tags are published.

The tests under `internal/adapter/reportsdk` prove the embedded HTTP Adapter's
route, governance, and request/response contracts. They are
not Remote E2E tests and do not establish SaaS parity. A Remote Report binding,
service authentication/token validation boundary, independently deployed HTTP
server, and deployment/runtime wiring do not exist in this repository today;
those are explicit blockers for claiming embedded/Remote parity.

Governed export clients should use Report's typed SDK request contracts and the
published browser client selected by the product. Operation prerequisites and
required headers are owned by the same Action/route definitions mounted by Runtime. Go verification
clients can call `report-sdk/contract.ApplyExportPrepareHeaders` to set the stable
idempotency key, auditable reason, and exact confirmation value together.
