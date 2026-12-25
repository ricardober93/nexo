package application

import "sync/atomic"

// IdempotencyMetrics exposes in-process counters and gauges about idempotency
// keys so a later observability phase can export them without adding a
// metrics dependency now.
type IdempotencyMetrics struct {
	keysInProgress   atomic.Int64
	keysRecovered    atomic.Int64
	keysRetried      atomic.Int64
	keysStillUnknown atomic.Int64
}

// IdempotencyMetricsSnapshot is a consistent-enough point-in-time view of the
// idempotency metrics.
type IdempotencyMetricsSnapshot struct {
	KeysInProgress   int64
	KeysRecovered    int64
	KeysRetried      int64
	KeysStillUnknown int64
}

// NewIdempotencyMetrics builds an empty metrics collector.
func NewIdempotencyMetrics() *IdempotencyMetrics {
	return &IdempotencyMetrics{}
}

// ObserveInProgress sets the gauge of keys currently in progress.
func (m *IdempotencyMetrics) ObserveInProgress(count int64) {
	if m == nil {
		return
	}
	m.keysInProgress.Store(count)
}

// ObserveRecovery accumulates the counters produced by one recovery run.
func (m *IdempotencyMetrics) ObserveRecovery(report RecoveryReport) {
	if m == nil {
		return
	}
	if report.Completed > 0 {
		m.keysRecovered.Add(int64(report.Completed))
	}
	if report.Retried > 0 {
		m.keysRetried.Add(int64(report.Retried))
	}
	if report.StillUnknown > 0 {
		m.keysStillUnknown.Add(int64(report.StillUnknown))
	}
}

// Snapshot returns the current metric values.
func (m *IdempotencyMetrics) Snapshot() IdempotencyMetricsSnapshot {
	if m == nil {
		return IdempotencyMetricsSnapshot{}
	}
	return IdempotencyMetricsSnapshot{
		KeysInProgress:   m.keysInProgress.Load(),
		KeysRecovered:    m.keysRecovered.Load(),
		KeysRetried:      m.keysRetried.Load(),
		KeysStillUnknown: m.keysStillUnknown.Load(),
	}
}
