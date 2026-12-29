package assistant

import (
	"sync/atomic"
	"time"
)

// PipelineMetrics counts conversation pipeline events for observability.
type PipelineMetrics struct {
	TurnsClaimed      atomic.Int64
	TurnsCompleted    atomic.Int64
	TurnsRetried      atomic.Int64
	TurnsFailed       atomic.Int64
	TurnStale         atomic.Int64
	OutboundClaimed   atomic.Int64
	OutboundSent      atomic.Int64
	OutboundRetried   atomic.Int64
	OutboundFailed    atomic.Int64
	LastTurnLatencyMs atomic.Int64
}

// PipelineMetricsSnapshot is a JSON-friendly copy of the counters.
type PipelineMetricsSnapshot struct {
	TurnsClaimed      int64   `json:"turns_claimed_total"`
	TurnsCompleted    int64   `json:"turns_completed_total"`
	TurnsRetried      int64   `json:"turns_retried_total"`
	TurnsFailed       int64   `json:"turns_failed_total"`
	TurnsStale        int64   `json:"turns_stale_rejected_total"`
	OutboundClaimed   int64   `json:"outbound_claimed_total"`
	OutboundSent      int64   `json:"outbound_sent_total"`
	OutboundRetried   int64   `json:"outbound_retried_total"`
	OutboundFailed    int64   `json:"outbound_failed_total"`
	LastTurnLatencyMs int64   `json:"last_turn_latency_ms"`
	ProviderGate      GateSnapshot `json:"provider_gate"`
}

// PipelineMetrics returns the live pipeline counters.
func (s *Sink) PipelineMetrics() PipelineMetricsSnapshot {
	if s == nil || s.metrics == nil {
		return PipelineMetricsSnapshot{}
	}
	return PipelineMetricsSnapshot{
		TurnsClaimed:      s.metrics.TurnsClaimed.Load(),
		TurnsCompleted:    s.metrics.TurnsCompleted.Load(),
		TurnsRetried:      s.metrics.TurnsRetried.Load(),
		TurnsFailed:       s.metrics.TurnsFailed.Load(),
		TurnsStale:        s.metrics.TurnStale.Load(),
		OutboundClaimed:   s.metrics.OutboundClaimed.Load(),
		OutboundSent:      s.metrics.OutboundSent.Load(),
		OutboundRetried:   s.metrics.OutboundRetried.Load(),
		OutboundFailed:    s.metrics.OutboundFailed.Load(),
		LastTurnLatencyMs: s.metrics.LastTurnLatencyMs.Load(),
		ProviderGate:      s.gate.Snapshot(),
	}
}

func recordLatency(metrics *PipelineMetrics, started time.Time) {
	if metrics == nil {
		return
	}
	metrics.LastTurnLatencyMs.Store(time.Since(started).Milliseconds())
}
