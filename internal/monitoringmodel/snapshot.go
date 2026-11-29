package monitoringmodel

import "time"

const ObservationWindow = 5 * time.Minute

// PersistenceSnapshot contains only installation-level facts from
// Report-owned durable state. Export jobs and artifacts deliberately do not
// appear here because Data Exchange owns them after Report submits a job.
type PersistenceSnapshot struct {
	ObservedAt       time.Time
	LiveRefreshes    int64
	ExpiredRefreshes int64
	FailedRefreshes  int64
	OldestRecoveryAt time.Time
	Arrivals         int64
	Completions      int64
	TerminalTotal    int64
	TerminalGood     int64
	TerminalBad      int64
}

type ExportSnapshot struct {
	Window       time.Duration
	Total        int64
	Failures     int64
	LatencyTotal time.Duration
}

type RuntimeSnapshot struct {
	ExportConfigured bool
	Export           ExportSnapshot
}
