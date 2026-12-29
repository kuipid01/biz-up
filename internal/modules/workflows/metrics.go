package workflows

import (
	"sync"
	"sync/atomic"
	"time"
)

// Metrics is a small bounded-cardinality registry. It intentionally avoids
// per-customer/order labels. It is exposed through the API as JSON; a real
// deployment can also scrape it into its monitoring stack.
type Metrics struct {
	EventsReceived   atomic.Int64
	EventsProcessed  atomic.Int64
	EventsFailed     atomic.Int64
	EventsDuplicate  atomic.Int64
	EventsNoMatch    atomic.Int64
	ExecutionsTotal  atomic.Int64
	ExecutionsFailed atomic.Int64
	NodeFailures     atomic.Int64
	NodeRetries      atomic.Int64
	ValidationFailed    atomic.Int64
	ProviderFailures    atomic.Int64
	BackgroundCompleted atomic.Int64
	BackgroundFailed    atomic.Int64
	BackgroundDead      atomic.Int64

	mu              sync.Mutex
	executionNanos  int64
	executionCount  int64
	nodeTypeFailure map[string]int64
}

func NewMetrics() *Metrics {
	return &Metrics{nodeTypeFailure: map[string]int64{}}
}

func (m *Metrics) RecordExecution(d time.Duration, failed bool) {
	m.ExecutionsTotal.Add(1)
	if failed {
		m.ExecutionsFailed.Add(1)
	}
	m.mu.Lock()
	m.executionNanos += d.Nanoseconds()
	m.executionCount++
	m.mu.Unlock()
}

func (m *Metrics) RecordNodeFailure(nodeType string) {
	m.NodeFailures.Add(1)
	m.mu.Lock()
	m.nodeTypeFailure[nodeType]++
	m.mu.Unlock()
}

type MetricsSnapshot struct {
	EventsReceived           int64            `json:"events_received_total"`
	EventsProcessed          int64            `json:"events_processed_total"`
	EventsFailed             int64            `json:"events_failed_total"`
	EventsDuplicate          int64            `json:"events_duplicate_total"`
	EventsNoMatch            int64            `json:"events_no_match_total"`
	ExecutionsTotal          int64            `json:"workflow_executions_total"`
	ExecutionsFailed         int64            `json:"workflow_executions_failed_total"`
	NodeFailures             int64            `json:"node_failures_total"`
	NodeRetries              int64            `json:"node_retries_total"`
	ValidationFailures       int64            `json:"workflow_validation_failures_total"`
	ProviderFailures         int64            `json:"provider_failures_total"`
	BackgroundCompleted      int64            `json:"background_jobs_completed_total"`
	BackgroundFailed         int64            `json:"background_jobs_failed_total"`
	BackgroundDead           int64            `json:"background_jobs_dead_total"`
	ExecutionDurationSeconds float64          `json:"workflow_execution_duration_seconds_avg"`
	NodeFailuresByType       map[string]int64 `json:"node_failures_by_type"`
}

func (m *Metrics) Snapshot() MetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	avg := 0.0
	if m.executionCount > 0 {
		avg = float64(m.executionNanos) / float64(m.executionCount) / float64(time.Second)
	}
	byType := make(map[string]int64, len(m.nodeTypeFailure))
	for k, v := range m.nodeTypeFailure {
		byType[k] = v
	}
	return MetricsSnapshot{
		EventsReceived:           m.EventsReceived.Load(),
		EventsProcessed:          m.EventsProcessed.Load(),
		EventsFailed:             m.EventsFailed.Load(),
		EventsDuplicate:          m.EventsDuplicate.Load(),
		EventsNoMatch:            m.EventsNoMatch.Load(),
		ExecutionsTotal:          m.ExecutionsTotal.Load(),
		ExecutionsFailed:         m.ExecutionsFailed.Load(),
		NodeFailures:             m.NodeFailures.Load(),
		NodeRetries:              m.NodeRetries.Load(),
		ValidationFailures:       m.ValidationFailed.Load(),
		ProviderFailures:         m.ProviderFailures.Load(),
		BackgroundCompleted:      m.BackgroundCompleted.Load(),
		BackgroundFailed:         m.BackgroundFailed.Load(),
		BackgroundDead:           m.BackgroundDead.Load(),
		ExecutionDurationSeconds: avg,
		NodeFailuresByType:       byType,
	}
}
