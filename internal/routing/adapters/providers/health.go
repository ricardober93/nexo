package providers

import (
	"sort"
	"sync"
	"time"
)

// HealthConfig configures observed provider health and the circuit breaker.
type HealthConfig struct {
	// Window is the observation window used to compute success rate and p95
	// latency.
	Window time.Duration
	// BreakerFailureThreshold is the number of consecutive failures that opens
	// the circuit breaker. Zero disables the breaker.
	BreakerFailureThreshold int
	// BreakerOpenDuration is how long an open breaker excludes the provider
	// before a half-open probe is allowed.
	BreakerOpenDuration time.Duration
	// Clock returns the current time; nil uses time.Now.
	Clock func() time.Time
}

// DefaultHealthConfig returns conservative defaults for observed health.
func DefaultHealthConfig() HealthConfig {
	return HealthConfig{
		Window:                  5 * time.Minute,
		BreakerFailureThreshold: 5,
		BreakerOpenDuration:     30 * time.Second,
	}
}

// Metrics is the observed health snapshot of one provider.
type Metrics struct {
	SuccessRate  float64
	LatencyP95Ms int
	HasTraffic   bool
	CircuitOpen  bool
}

type observation struct {
	at        time.Time
	latencyMS int
	success   bool
}

type breakerState struct {
	consecutiveFailures int
	openedAt            time.Time
}

// HealthTracker records observed provider operations and derives health
// metrics and circuit-breaker state from them.
type HealthTracker struct {
	mu       sync.Mutex
	cfg      HealthConfig
	now      func() time.Time
	obs      map[string][]observation
	breakers map[string]*breakerState
}

// NewHealthTracker builds a tracker with the supplied configuration.
func NewHealthTracker(cfg HealthConfig) *HealthTracker {
	if cfg.Window <= 0 {
		cfg.Window = 5 * time.Minute
	}
	if cfg.BreakerOpenDuration <= 0 {
		cfg.BreakerOpenDuration = 30 * time.Second
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &HealthTracker{
		cfg:      cfg,
		now:      cfg.Clock,
		obs:      make(map[string][]observation),
		breakers: make(map[string]*breakerState),
	}
}

// Record stores one observed operation result for providerID.
func (t *HealthTracker) Record(providerID string, latency time.Duration, success bool) {
	if providerID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now().UTC()
	latencyMS := int(latency.Milliseconds())
	if latencyMS < 0 {
		latencyMS = 0
	}
	entries := pruneObservations(t.obs[providerID], now.Add(-t.cfg.Window))
	entries = append(entries, observation{at: now, latencyMS: latencyMS, success: success})
	t.obs[providerID] = entries

	state := t.breakers[providerID]
	if state == nil {
		state = &breakerState{}
		t.breakers[providerID] = state
	}
	if success {
		state.consecutiveFailures = 0
		state.openedAt = time.Time{}
		return
	}
	state.consecutiveFailures++
	if t.cfg.BreakerFailureThreshold > 0 && state.consecutiveFailures >= t.cfg.BreakerFailureThreshold {
		state.openedAt = now
	}
}

// Metrics returns the observed metrics and breaker state of providerID.
func (t *HealthTracker) Metrics(providerID string) Metrics {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now().UTC()
	entries := pruneObservations(t.obs[providerID], now.Add(-t.cfg.Window))
	t.obs[providerID] = entries
	out := Metrics{}
	if state := t.breakers[providerID]; state != nil && !state.openedAt.IsZero() {
		out.CircuitOpen = now.Sub(state.openedAt) < t.cfg.BreakerOpenDuration
	}
	if len(entries) == 0 {
		return out
	}
	out.HasTraffic = true
	successes := 0
	latencies := make([]int, 0, len(entries))
	for _, entry := range entries {
		if entry.success {
			successes++
		}
		latencies = append(latencies, entry.latencyMS)
	}
	out.SuccessRate = float64(successes) / float64(len(entries))
	sort.Ints(latencies)
	idx := (95*len(latencies)+99)/100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(latencies) {
		idx = len(latencies) - 1
	}
	out.LatencyP95Ms = latencies[idx]
	return out
}

func pruneObservations(entries []observation, cutoff time.Time) []observation {
	if len(entries) == 0 {
		return nil
	}
	kept := entries[:0]
	for _, entry := range entries {
		if !entry.at.Before(cutoff) {
			kept = append(kept, entry)
		}
	}
	return kept
}
