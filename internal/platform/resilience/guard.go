// Package resilience provides deadlines, retries, circuit breakers and
// bulkheads for outbound provider calls. It is a technical platform package;
// domain and application layers do not import it.
package resilience

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

// Circuit breaker states.
const (
	StateClosed   = "CLOSED"
	StateOpen     = "OPEN"
	StateHalfOpen = "HALF_OPEN"
)

// BreakerConfig configures the per-provider circuit breaker.
type BreakerConfig struct {
	FailureThreshold int
	OpenFor          time.Duration
	HalfOpenMaxCalls int
}

// BulkheadConfig configures the per-provider concurrency limit.
type BulkheadConfig struct {
	MaxConcurrent int
	MaxWait       time.Duration
}

// RetryConfig configures bounded retries with exponential backoff and jitter.
type RetryConfig struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
}

// Config groups the resilience settings of a Guard.
type Config struct {
	Breaker           BreakerConfig
	Bulkhead          BulkheadConfig
	Retry             RetryConfig
	ObservationWindow time.Duration
	AttemptTimeout    time.Duration
	Clock             func() time.Time
	Jitter            func() float64
	Sleep             func(context.Context, time.Duration) error
}

// ProviderHealth is the observable health snapshot of one provider.
type ProviderHealth struct {
	State         string
	Healthy       bool
	InFlight      int
	SuccessRate   float64
	LatencyP95Ms  int
	HasTraffic    bool
	RejectedCalls int64
}

type observation struct {
	at        time.Time
	latencyMS int
	success   bool
}

type breakerState struct {
	state         string
	failures      int
	openedAt      time.Time
	halfOpenCalls int
}

type providerState struct {
	breaker  breakerState
	inFlight int
	rejected int64
	obs      []observation
	sem      chan struct{}
}

// Guard applies per-provider circuit breakers, bulkheads and bounded retries
// around outbound calls and records observed health metrics.
type Guard struct {
	cfg       Config
	mu        sync.Mutex
	providers map[string]*providerState
}

// NewGuard builds a guard with safe defaults for omitted settings.
func NewGuard(cfg Config) *Guard {
	if cfg.ObservationWindow <= 0 {
		cfg.ObservationWindow = 5 * time.Minute
	}
	if cfg.Breaker.OpenFor <= 0 {
		cfg.Breaker.OpenFor = 30 * time.Second
	}
	if cfg.Breaker.HalfOpenMaxCalls <= 0 {
		cfg.Breaker.HalfOpenMaxCalls = 1
	}
	if cfg.Retry.MaxAttempts <= 0 {
		cfg.Retry.MaxAttempts = 1
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Jitter == nil {
		cfg.Jitter = rand.Float64
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepWithContext
	}
	return &Guard{
		cfg:       cfg,
		providers: make(map[string]*providerState),
	}
}

// Register initializes state for a provider so it appears in metrics before
// the first call.
func (g *Guard) Register(providerID string) {
	if providerID == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stateLocked(providerID)
}

func (g *Guard) stateLocked(providerID string) *providerState {
	state, ok := g.providers[providerID]
	if ok {
		return state
	}
	state = &providerState{breaker: breakerState{state: StateClosed}}
	if g.cfg.Bulkhead.MaxConcurrent > 0 {
		state.sem = make(chan struct{}, g.cfg.Bulkhead.MaxConcurrent)
	}
	g.providers[providerID] = state
	return state
}

// Execute runs fn with the configured deadline, bulkhead, retries and circuit
// breaker for providerID. Only NO_EFFECT errors are retried; unknown outcomes
// and definitive failures are returned immediately.
func (g *Guard) Execute(
	ctx context.Context,
	providerID string,
	fn func(context.Context) (providers.OperationResult, error),
) (providers.OperationResult, error) {
	attempts := g.cfg.Retry.MaxAttempts
	if attempts <= 0 {
		attempts = 1
	}
	var (
		lastResult providers.OperationResult
		lastErr    error
	)
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return lastResult, preSendError(err)
		}
		release, err := g.beforeCall(ctx, providerID)
		if err != nil {
			return providers.OperationResult{}, err
		}
		callCtx := ctx
		var cancel context.CancelFunc
		if g.cfg.AttemptTimeout > 0 {
			callCtx, cancel = context.WithTimeout(ctx, g.cfg.AttemptTimeout)
		}
		started := g.cfg.Clock()
		result, panicked, panicVal, callErr := invokeProvider(callCtx, fn)
		latency := g.cfg.Clock().Sub(started)
		if cancel != nil {
			cancel()
		}
		if panicked {
			callErr = &providers.Error{Class: providers.ErrorClassUnknownOutcome, Code: "PANIC", Message: "provider call panicked"}
		}
		callErr = normalizeError(callErr)
		g.afterCall(providerID, latency, result, callErr, release)
		if panicked {
			panic(panicVal)
		}
		lastResult, lastErr = result, callErr
		if callErr == nil {
			return result, nil
		}
		if errorClass(callErr) != providers.ErrorClassNoEffect {
			return result, callErr
		}
		if attempt == attempts {
			break
		}
		delay := g.backoff(attempt)
		if delay > 0 {
			if err := g.cfg.Sleep(ctx, delay); err != nil {
				// Deadline expiry before the next send is still NO_EFFECT;
				// client cancellation must stop without looking retryable.
				return lastResult, preSendError(err)
			}
		}
	}
	return lastResult, lastErr
}

func (g *Guard) beforeCall(ctx context.Context, providerID string) (func(), error) {
	now := g.cfg.Clock()
	g.mu.Lock()
	state := g.stateLocked(providerID)
	switch state.breaker.state {
	case "", StateClosed:
		state.breaker.state = StateClosed
	case StateOpen:
		if now.Sub(state.breaker.openedAt) >= g.cfg.Breaker.OpenFor {
			state.breaker.state = StateHalfOpen
			state.breaker.halfOpenCalls = 0
		} else {
			state.rejected++
			g.mu.Unlock()
			return nil, &providers.Error{Class: providers.ErrorClassNoEffect, Code: "CIRCUIT_OPEN", Message: fmt.Sprintf("circuit breaker is open for %s", providerID)}
		}
	}
	probe := false
	if state.breaker.state == StateHalfOpen {
		if state.breaker.halfOpenCalls >= g.cfg.Breaker.HalfOpenMaxCalls {
			state.rejected++
			g.mu.Unlock()
			return nil, &providers.Error{Class: providers.ErrorClassNoEffect, Code: "CIRCUIT_OPEN", Message: fmt.Sprintf("circuit breaker half-open probe limit reached for %s", providerID)}
		}
		state.breaker.halfOpenCalls++
		probe = true
	}
	sem := state.sem
	g.mu.Unlock()

	if sem != nil {
		if err := acquireSemaphore(ctx, sem, g.cfg.Bulkhead.MaxWait); err != nil {
			g.mu.Lock()
			current := g.stateLocked(providerID)
			current.rejected++
			// A rejected probe never reaches afterCall; release its slot so
			// the half-open breaker cannot wedge forever.
			if probe && current.breaker.state == StateHalfOpen && current.breaker.halfOpenCalls > 0 {
				current.breaker.halfOpenCalls--
			}
			g.mu.Unlock()
			return nil, err
		}
	}
	g.mu.Lock()
	state = g.stateLocked(providerID)
	state.inFlight++
	g.mu.Unlock()
	release := func() {
		if sem != nil {
			<-sem
		}
		g.mu.Lock()
		state := g.stateLocked(providerID)
		if state.inFlight > 0 {
			state.inFlight--
		}
		g.mu.Unlock()
	}
	return release, nil
}

func acquireSemaphore(ctx context.Context, sem chan struct{}, maxWait time.Duration) error {
	if err := ctx.Err(); err != nil {
		return preSendError(err)
	}
	if maxWait <= 0 {
		select {
		case sem <- struct{}{}:
			return nil
		case <-ctx.Done():
			return preSendError(ctx.Err())
		default:
			return &providers.Error{Class: providers.ErrorClassNoEffect, Code: "BULKHEAD_FULL", Message: "provider concurrency limit reached"}
		}
	}
	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return preSendError(ctx.Err())
	case <-timer.C:
		return &providers.Error{Class: providers.ErrorClassNoEffect, Code: "BULKHEAD_FULL", Message: "provider concurrency limit reached"}
	}
}

func invokeProvider(ctx context.Context, fn func(context.Context) (providers.OperationResult, error)) (result providers.OperationResult, panicked bool, panicVal any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			panicked = true
			panicVal = recovered
		}
	}()
	result, err = fn(ctx)
	return result, false, nil, err
}

func (g *Guard) afterCall(providerID string, latency time.Duration, result providers.OperationResult, err error, release func()) {
	defer release()
	now := g.cfg.Clock()
	g.mu.Lock()
	defer g.mu.Unlock()
	state := g.stateLocked(providerID)
	state.obs = prune(state.obs, now.Add(-g.cfg.ObservationWindow))
	latencyMS := int(latency.Milliseconds())
	if latencyMS < 0 {
		latencyMS = 0
	}
	state.obs = append(state.obs, observation{
		at:        now,
		latencyMS: latencyMS,
		success:   err == nil && result.Status == providers.StatusSucceeded,
	})

	failed := err != nil || result.Status == providers.StatusUnknown
	responded := err == nil && (result.Status == providers.StatusSucceeded || result.Status == providers.StatusFailed)
	switch state.breaker.state {
	case StateHalfOpen:
		if responded {
			state.breaker = breakerState{state: StateClosed}
		} else if failed {
			state.breaker = breakerState{state: StateOpen, openedAt: now}
		}
	case StateOpen:
		if failed {
			state.breaker.openedAt = now
		}
	default:
		if responded {
			state.breaker.failures = 0
			state.breaker.state = StateClosed
		} else if failed {
			state.breaker.failures++
			if g.cfg.Breaker.FailureThreshold > 0 && state.breaker.failures >= g.cfg.Breaker.FailureThreshold {
				state.breaker = breakerState{state: StateOpen, openedAt: now}
			}
		}
	}
}

func (g *Guard) backoff(attempt int) time.Duration {
	base := g.cfg.Retry.BaseDelay
	if base <= 0 {
		return 0
	}
	delay := base
	for i := 1; i < attempt; i++ {
		delay *= 2
		if g.cfg.Retry.MaxDelay > 0 && delay >= g.cfg.Retry.MaxDelay {
			delay = g.cfg.Retry.MaxDelay
			break
		}
	}
	if g.cfg.Retry.MaxDelay > 0 && delay > g.cfg.Retry.MaxDelay {
		delay = g.cfg.Retry.MaxDelay
	}
	factor := g.cfg.Jitter()
	if factor < 0 {
		factor = 0
	}
	if factor >= 1 {
		factor = 0.999999
	}
	return time.Duration(float64(delay) * factor)
}

// Snapshot returns the observed health and breaker state of providerID.
func (g *Guard) Snapshot(providerID string) ProviderHealth {
	now := g.cfg.Clock()
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.providers[providerID]
	if !ok {
		return ProviderHealth{State: StateClosed, Healthy: true}
	}
	state.obs = prune(state.obs, now.Add(-g.cfg.ObservationWindow))
	health := ProviderHealth{
		State:         state.breaker.state,
		InFlight:      state.inFlight,
		RejectedCalls: state.rejected,
	}
	if health.State == "" {
		health.State = StateClosed
	}
	health.Healthy = health.State != StateOpen
	if len(state.obs) == 0 {
		return health
	}
	health.HasTraffic = true
	successes := 0
	latencies := make([]int, 0, len(state.obs))
	for _, entry := range state.obs {
		if entry.success {
			successes++
		}
		latencies = append(latencies, entry.latencyMS)
	}
	health.SuccessRate = float64(successes) / float64(len(state.obs))
	sort.Ints(latencies)
	idx := (95*len(latencies)+99)/100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(latencies) {
		idx = len(latencies) - 1
	}
	health.LatencyP95Ms = latencies[idx]
	return health
}

// MetricsText renders breaker state, health, in-flight calls and rejected
// calls in Prometheus text format.
func (g *Guard) MetricsText() string {
	g.mu.Lock()
	ids := make([]string, 0, len(g.providers))
	for id := range g.providers {
		ids = append(ids, id)
	}
	g.mu.Unlock()
	sort.Strings(ids)
	var b strings.Builder
	b.WriteString("# HELP nexo_provider_circuit_state Circuit breaker state (0=closed, 1=half_open, 2=open)\n")
	b.WriteString("# TYPE nexo_provider_circuit_state gauge\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "nexo_provider_circuit_state{provider_id=%q} %d\n", id, circuitStateValue(g.Snapshot(id).State))
	}
	b.WriteString("# HELP nexo_provider_circuit_healthy Whether the provider circuit is not open\n")
	b.WriteString("# TYPE nexo_provider_circuit_healthy gauge\n")
	for _, id := range ids {
		healthy := 0
		if g.Snapshot(id).Healthy {
			healthy = 1
		}
		fmt.Fprintf(&b, "nexo_provider_circuit_healthy{provider_id=%q} %d\n", id, healthy)
	}
	b.WriteString("# HELP nexo_provider_bulkhead_in_flight Current in-flight provider calls\n")
	b.WriteString("# TYPE nexo_provider_bulkhead_in_flight gauge\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "nexo_provider_bulkhead_in_flight{provider_id=%q} %d\n", id, g.Snapshot(id).InFlight)
	}
	b.WriteString("# HELP nexo_provider_calls_rejected_total Provider calls rejected by breaker or bulkhead\n")
	b.WriteString("# TYPE nexo_provider_calls_rejected_total counter\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "nexo_provider_calls_rejected_total{provider_id=%q} %d\n", id, g.Snapshot(id).RejectedCalls)
	}
	return b.String()
}

func circuitStateValue(state string) int {
	switch state {
	case StateOpen:
		return 2
	case StateHalfOpen:
		return 1
	default:
		return 0
	}
}

func prune(entries []observation, cutoff time.Time) []observation {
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

func normalizeError(err error) error {
	if err == nil {
		return nil
	}
	var providerErr *providers.Error
	if errors.As(err, &providerErr) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &providers.Error{Class: providers.ErrorClassUnknownOutcome, Code: "TIMEOUT", Message: err.Error()}
	}
	if errors.Is(err, context.Canceled) {
		return &providers.Error{Class: providers.ErrorClassUnknownOutcome, Code: "CONTEXT_DONE", Message: err.Error()}
	}
	return &providers.Error{Class: providers.ErrorClassUnknownOutcome, Code: "TRANSPORT_ERROR", Message: err.Error()}
}

func contextError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &providers.Error{Class: providers.ErrorClassUnknownOutcome, Code: "TIMEOUT", Message: err.Error()}
	}
	return &providers.Error{Class: providers.ErrorClassUnknownOutcome, Code: "CONTEXT_DONE", Message: err.Error()}
}

// preSendError classifies failures that happen before any provider request is
// sent. A deadline before send is NO_EFFECT and can fail over safely; client
// cancellation stays a non-retryable uncertain outcome so callers stop.
func preSendError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &providers.Error{Class: providers.ErrorClassNoEffect, Code: "DEADLINE_BEFORE_SEND", Message: err.Error()}
	}
	return contextError(err)
}

func errorClass(err error) providers.ErrorClass {
	var providerErr *providers.Error
	if errors.As(err, &providerErr) {
		return providerErr.Class
	}
	return providers.ErrorClassUnknownOutcome
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
