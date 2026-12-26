package resilience

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

func noEffectErr(code string) error {
	return &providers.Error{Class: providers.ErrorClassNoEffect, Code: code, Message: "unavailable"}
}

func providerErrorCode(err error) string {
	var providerErr *providers.Error
	if errors.As(err, &providerErr) {
		return providerErr.Code
	}
	return ""
}

func providerErrorClass(err error) providers.ErrorClass {
	var providerErr *providers.Error
	if errors.As(err, &providerErr) {
		return providerErr.Class
	}
	return ""
}

func TestBreakerOpensRejectsAndClosesAfterProbe(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	guard := NewGuard(Config{
		Breaker: BreakerConfig{FailureThreshold: 2, OpenFor: 10 * time.Second, HalfOpenMaxCalls: 1},
		Retry:   RetryConfig{MaxAttempts: 1},
		Clock:   func() time.Time { return now },
		Jitter:  func() float64 { return 0.5 },
		Sleep:   func(context.Context, time.Duration) error { return nil },
	})
	var calls int
	fail := true
	fn := func(context.Context) (providers.OperationResult, error) {
		calls++
		if fail {
			return providers.OperationResult{}, noEffectErr("UNAVAILABLE")
		}
		return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref"}, nil
	}
	for i := 0; i < 2; i++ {
		if _, err := guard.Execute(context.Background(), "alpha-pay", fn); err == nil {
			t.Fatalf("failure %d returned nil error", i+1)
		}
	}
	if health := guard.Snapshot("alpha-pay"); health.State != StateOpen || health.Healthy {
		t.Fatalf("health after threshold = %+v, want OPEN", health)
	}
	if _, err := guard.Execute(context.Background(), "alpha-pay", fn); providerErrorCode(err) != "CIRCUIT_OPEN" {
		t.Fatalf("open breaker error = %v, want CIRCUIT_OPEN", err)
	}
	if calls != 2 {
		t.Fatalf("calls while breaker open = %d, want 2 (no provider call)", calls)
	}
	if health := guard.Snapshot("alpha-pay"); health.RejectedCalls != 1 {
		t.Fatalf("rejected calls = %d, want 1", health.RejectedCalls)
	}

	// After OpenFor the breaker allows a half-open probe; a failure reopens it.
	now = now.Add(11 * time.Second)
	if _, err := guard.Execute(context.Background(), "alpha-pay", fn); providerErrorCode(err) != "UNAVAILABLE" {
		t.Fatalf("half-open failure error = %v, want UNAVAILABLE", err)
	}
	if health := guard.Snapshot("alpha-pay"); health.State != StateOpen {
		t.Fatalf("health after failed probe = %+v, want OPEN", health)
	}
	// A successful probe closes the breaker.
	now = now.Add(11 * time.Second)
	fail = false
	result, err := guard.Execute(context.Background(), "alpha-pay", fn)
	if err != nil || result.Status != providers.StatusSucceeded {
		t.Fatalf("half-open success = %+v, %v", result, err)
	}
	if health := guard.Snapshot("alpha-pay"); health.State != StateClosed || !health.Healthy {
		t.Fatalf("health after successful probe = %+v, want CLOSED", health)
	}
	if calls != 4 {
		t.Fatalf("calls = %d, want 4", calls)
	}
}

func TestBulkheadLimitsConcurrencyAndRespectsDeadline(t *testing.T) {
	guard := NewGuard(Config{
		Bulkhead: BulkheadConfig{MaxConcurrent: 1, MaxWait: 10 * time.Millisecond},
		Retry:    RetryConfig{MaxAttempts: 1},
	})
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
			close(entered)
			<-release
			return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref"}, nil
		})
		done <- err
	}()
	<-entered

	var rejectedCalls int32
	fn := func(context.Context) (providers.OperationResult, error) {
		atomic.AddInt32(&rejectedCalls, 1)
		return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref2"}, nil
	}
	if _, err := guard.Execute(context.Background(), "alpha-pay", fn); providerErrorCode(err) != "BULKHEAD_FULL" {
		t.Fatalf("bulkhead rejection error = %v, want BULKHEAD_FULL", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Millisecond)
	defer cancel()
	if _, err := guard.Execute(ctx, "alpha-pay", fn); providerErrorClass(err) != providers.ErrorClassNoEffect || providerErrorCode(err) != "DEADLINE_BEFORE_SEND" {
		t.Fatalf("deadline while waiting bulkhead error = %v, want NO_EFFECT/DEADLINE_BEFORE_SEND", err)
	}
	if atomic.LoadInt32(&rejectedCalls) != 0 {
		t.Fatalf("rejected calls executed fn %d times, want 0", rejectedCalls)
	}
	health := guard.Snapshot("alpha-pay")
	if health.InFlight != 1 || health.RejectedCalls < 2 {
		t.Fatalf("health while saturated = %+v", health)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first call error = %v", err)
	}
	if _, err := guard.Execute(context.Background(), "alpha-pay", fn); err != nil {
		t.Fatalf("call after release error = %v", err)
	}
	if atomic.LoadInt32(&rejectedCalls) != 1 {
		t.Fatalf("calls after release = %d, want 1", rejectedCalls)
	}
	if health := guard.Snapshot("alpha-pay"); health.InFlight != 0 {
		t.Fatalf("in-flight after release = %d, want 0", health.InFlight)
	}
}

func TestRetryOnlyNoEffectWithBackoffAndDeadline(t *testing.T) {
	var delays []time.Duration
	guard := NewGuard(Config{
		Retry:  RetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: 10 * time.Millisecond},
		Jitter: func() float64 { return 0.5 },
		Sleep: func(_ context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			return nil
		},
	})
	var calls int
	result, err := guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		calls++
		if calls < 3 {
			return providers.OperationResult{}, noEffectErr("CONNECTION_REFUSED")
		}
		return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref"}, nil
	})
	if err != nil || result.Status != providers.StatusSucceeded || calls != 3 {
		t.Fatalf("retry result = %+v, %v, calls=%d", result, err, calls)
	}
	if len(delays) != 2 || delays[0] != 500*time.Microsecond || delays[1] != time.Millisecond {
		t.Fatalf("backoff delays = %v, want [500us 1ms]", delays)
	}

	calls = 0
	_, err = guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		calls++
		return providers.OperationResult{}, &providers.Error{Class: providers.ErrorClassUnknownOutcome, Code: "TIMEOUT", Message: "lost"}
	})
	if providerErrorClass(err) != providers.ErrorClassUnknownOutcome || calls != 1 {
		t.Fatalf("unknown outcome error = %v, calls=%d, want no retry", err, calls)
	}

	calls = 0
	_, err = guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		calls++
		return providers.OperationResult{}, &providers.Error{Class: providers.ErrorClassDefinitiveFailure, Code: "REJECTED", Message: "declined"}
	})
	if providerErrorClass(err) != providers.ErrorClassDefinitiveFailure || calls != 1 {
		t.Fatalf("definitive failure error = %v, calls=%d, want no retry", err, calls)
	}

	calls = 0
	_, err = guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		calls++
		return providers.OperationResult{}, noEffectErr("UNAVAILABLE")
	})
	if providerErrorCode(err) != "UNAVAILABLE" || calls != 3 {
		t.Fatalf("exhausted retries error = %v, calls=%d, want 3", err, calls)
	}

	deadlineGuard := NewGuard(Config{Retry: RetryConfig{MaxAttempts: 3}, AttemptTimeout: 5 * time.Millisecond})
	calls = 0
	_, err = deadlineGuard.Execute(context.Background(), "alpha-pay", func(ctx context.Context) (providers.OperationResult, error) {
		calls++
		<-ctx.Done()
		return providers.OperationResult{}, ctx.Err()
	})
	if providerErrorClass(err) != providers.ErrorClassUnknownOutcome || providerErrorCode(err) != "TIMEOUT" || calls != 1 {
		t.Fatalf("deadline error = %v, calls=%d, want UNKNOWN_OUTCOME/TIMEOUT once", err, calls)
	}
}

func TestGuardSnapshotMetricsAndText(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	guard := NewGuard(Config{
		ObservationWindow: time.Minute,
		Clock:             func() time.Time { return now },
		Retry:             RetryConfig{MaxAttempts: 1},
	})
	guard.Register("alpha-pay")
	if text := guard.MetricsText(); !strings.Contains(text, `nexo_provider_circuit_state{provider_id="alpha-pay"} 0`) {
		t.Fatalf("registered metrics text missing provider: %s", text)
	}
	if _, err := guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		now = now.Add(10 * time.Millisecond)
		return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref"}, nil
	}); err != nil {
		t.Fatalf("successful call error = %v", err)
	}
	if _, err := guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		now = now.Add(20 * time.Millisecond)
		return providers.OperationResult{Status: providers.StatusFailed, FailureClass: providers.FailureDeclined}, nil
	}); err != nil {
		t.Fatalf("declined call returned transport error = %v", err)
	}
	health := guard.Snapshot("alpha-pay")
	if !health.HasTraffic || health.SuccessRate != 0.5 || health.LatencyP95Ms != 20 || health.State != StateClosed {
		t.Fatalf("health = %+v", health)
	}
	if text := guard.MetricsText(); !strings.Contains(text, "nexo_provider_calls_rejected_total") {
		t.Fatalf("metrics text missing rejected metric: %s", text)
	}
	now = now.Add(2 * time.Minute)
	if health := guard.Snapshot("alpha-pay"); health.HasTraffic {
		t.Fatalf("expired observations still present: %+v", health)
	}
}

type fakeGateway struct {
	results []providers.OperationResult
	errs    []error
	calls   int
}

func (f *fakeGateway) next() (providers.OperationResult, error) {
	idx := f.calls
	f.calls++
	if idx < len(f.results) {
		var err error
		if idx < len(f.errs) {
			err = f.errs[idx]
		}
		return f.results[idx], err
	}
	return providers.OperationResult{}, nil
}

func (f *fakeGateway) Authorize(context.Context, providers.AuthorizeRequest) (providers.OperationResult, error) {
	return f.next()
}
func (f *fakeGateway) Capture(context.Context, providers.CaptureRequest) (providers.OperationResult, error) {
	return f.next()
}
func (f *fakeGateway) Cancel(context.Context, providers.CancelRequest) (providers.OperationResult, error) {
	return f.next()
}
func (f *fakeGateway) Refund(context.Context, providers.RefundRequest) (providers.OperationResult, error) {
	return f.next()
}
func (f *fakeGateway) GetStatus(context.Context, providers.StatusRequest) (providers.OperationResult, error) {
	return providers.OperationResult{Status: providers.StatusNotFound}, nil
}
func (f *fakeGateway) Capabilities(context.Context) (providers.Capabilities, error) {
	return providers.Capabilities{}, nil
}

func TestGatewayRetriesThroughGuard(t *testing.T) {
	inner := &fakeGateway{
		results: []providers.OperationResult{{}, {Status: providers.StatusSucceeded, ProviderReference: "ref"}},
		errs:    []error{noEffectErr("UNAVAILABLE"), nil},
	}
	guard := NewGuard(Config{
		Retry:  RetryConfig{MaxAttempts: 2},
		Jitter: func() float64 { return 0 },
	})
	gateway := NewGateway(inner, guard)
	result, err := gateway.Authorize(context.Background(), providers.AuthorizeRequest{ProviderID: "alpha-pay"})
	if err != nil || result.Status != providers.StatusSucceeded || inner.calls != 2 {
		t.Fatalf("gateway authorize = %+v, %v, calls=%d", result, err, inner.calls)
	}
}

func TestRetryCancellationDuringBackoffDoesNotLookLikeNoEffect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	guard := NewGuard(Config{
		Retry:  RetryConfig{MaxAttempts: 3, BaseDelay: time.Second},
		Jitter: func() float64 { return 1 },
		Sleep: func(context.Context, time.Duration) error {
			cancel()
			return ctx.Err()
		},
	})
	var calls int
	_, err := guard.Execute(ctx, "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		calls++
		return providers.OperationResult{}, noEffectErr("UNAVAILABLE")
	})
	if providerErrorClass(err) != providers.ErrorClassUnknownOutcome {
		t.Fatalf("canceled retry error class = %v, want UNKNOWN_OUTCOME (err=%v)", providerErrorClass(err), err)
	}
	if calls != 1 {
		t.Fatalf("calls after cancellation = %d, want 1", calls)
	}
}

func TestHalfOpenProbeIsReleasedWhenBulkheadRejects(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	guard := NewGuard(Config{
		Breaker:  BreakerConfig{FailureThreshold: 1, OpenFor: 10 * time.Second, HalfOpenMaxCalls: 1},
		Bulkhead: BulkheadConfig{MaxConcurrent: 1, MaxWait: 0},
		Retry:    RetryConfig{MaxAttempts: 1},
		Clock:    func() time.Time { return now },
	})
	_, err := guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		return providers.OperationResult{}, noEffectErr("UNAVAILABLE")
	})
	if providerErrorCode(err) != "UNAVAILABLE" {
		t.Fatalf("failure error = %v, want UNAVAILABLE", err)
	}
	if health := guard.Snapshot("alpha-pay"); health.State != StateOpen {
		t.Fatalf("health after failure = %+v, want OPEN", health)
	}
	now = now.Add(11 * time.Second)
	guard.mu.Lock()
	guard.stateLocked("alpha-pay").sem <- struct{}{}
	guard.mu.Unlock()
	if _, err := guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref"}, nil
	}); providerErrorCode(err) != "BULKHEAD_FULL" {
		t.Fatalf("half-open probe under saturated bulkhead error = %v, want BULKHEAD_FULL", err)
	}
	guard.mu.Lock()
	<-guard.stateLocked("alpha-pay").sem
	guard.mu.Unlock()
	var calls int
	result, err := guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		calls++
		return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref"}, nil
	})
	if err != nil || result.Status != providers.StatusSucceeded || calls != 1 {
		t.Fatalf("probe after releasing bulkhead = %+v, %v, calls=%d", result, err, calls)
	}
	if health := guard.Snapshot("alpha-pay"); health.State != StateClosed {
		t.Fatalf("health after successful probe = %+v, want CLOSED", health)
	}
}

func TestProviderPanicReleasesBulkheadSlot(t *testing.T) {
	guard := NewGuard(Config{
		Bulkhead: BulkheadConfig{MaxConcurrent: 1, MaxWait: 0},
		Retry:    RetryConfig{MaxAttempts: 1},
	})
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		_, _ = guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
			panic("boom")
		})
	}()
	if health := guard.Snapshot("alpha-pay"); health.InFlight != 0 {
		t.Fatalf("in-flight after panic = %d, want 0", health.InFlight)
	}
	if _, err := guard.Execute(context.Background(), "alpha-pay", func(context.Context) (providers.OperationResult, error) {
		return providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref"}, nil
	}); err != nil {
		t.Fatalf("call after panic error = %v", err)
	}
}
