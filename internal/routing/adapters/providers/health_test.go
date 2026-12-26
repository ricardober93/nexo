package providers

import (
	"context"
	"errors"
	"testing"
	"time"

	providerport "github.com/ricardober93/nexo/internal/providers"
)

func TestHealthTrackerMetricsWindowAndBreaker(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tracker := NewHealthTracker(HealthConfig{
		Window:                  time.Minute,
		BreakerFailureThreshold: 2,
		BreakerOpenDuration:     30 * time.Second,
		Clock:                   func() time.Time { return now },
	})
	if metrics := tracker.Metrics("alpha-pay"); metrics.HasTraffic || metrics.CircuitOpen {
		t.Fatalf("empty metrics = %+v", metrics)
	}
	tracker.Record("alpha-pay", 10*time.Millisecond, true)
	tracker.Record("alpha-pay", 50*time.Millisecond, false)
	metrics := tracker.Metrics("alpha-pay")
	if !metrics.HasTraffic || metrics.SuccessRate != 0.5 || metrics.LatencyP95Ms != 50 || metrics.CircuitOpen {
		t.Fatalf("observed metrics = %+v", metrics)
	}
	// Two consecutive failures open the breaker.
	tracker.Record("alpha-pay", 20*time.Millisecond, false)
	tracker.Record("alpha-pay", 20*time.Millisecond, false)
	if metrics := tracker.Metrics("alpha-pay"); !metrics.CircuitOpen {
		t.Fatalf("breaker should be open: %+v", metrics)
	}
	// After the open duration the breaker is half-open and a success closes it.
	now = now.Add(31 * time.Second)
	if metrics := tracker.Metrics("alpha-pay"); metrics.CircuitOpen {
		t.Fatalf("breaker should allow half-open probe: %+v", metrics)
	}
	tracker.Record("alpha-pay", 5*time.Millisecond, true)
	if metrics := tracker.Metrics("alpha-pay"); metrics.CircuitOpen {
		t.Fatalf("breaker should be closed after success: %+v", metrics)
	}
	// All observations expire out of the window.
	now = now.Add(2 * time.Minute)
	if metrics := tracker.Metrics("alpha-pay"); metrics.HasTraffic {
		t.Fatalf("expired observations still present: %+v", metrics)
	}
}

type fakeLister struct{ caps []providerport.Capabilities }

func (f fakeLister) List(context.Context) ([]providerport.Capabilities, error) { return f.caps, nil }

func TestSourceUsesObservedMetricsCostsAndDefaults(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tracker := NewHealthTracker(HealthConfig{Window: time.Minute, BreakerFailureThreshold: 1, BreakerOpenDuration: time.Minute, Clock: func() time.Time { return now }})
	lister := fakeLister{caps: []providerport.Capabilities{
		{ProviderID: "alpha-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 1000, CostFixedMinor: 10, CostBps: 20},
		{ProviderID: "beta-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 1000, CostFixedMinor: 30},
	}}
	source := NewSource(lister, tracker, Defaults{SuccessRate: 0.9, LatencyP95Ms: 250})
	snapshot, err := source.Snapshot(context.Background(), "ten_1", nil)
	if err != nil || len(snapshot) != 2 {
		t.Fatalf("snapshot = %+v, err = %v", snapshot, err)
	}
	for _, candidate := range snapshot {
		if !candidate.MetricsDefaulted || candidate.SuccessRate != 0.9 || candidate.LatencyP95Ms != 250 || !candidate.Healthy {
			t.Fatalf("default candidate = %+v", candidate)
		}
	}
	if snapshot[0].CostFixedMinor != 10 || snapshot[0].CostBps != 20 {
		t.Fatalf("costs not mapped: %+v", snapshot[0])
	}
	tracker.Record("alpha-pay", 40*time.Millisecond, true)
	tracker.Record("beta-pay", 5*time.Millisecond, false)
	snapshot, err = source.Snapshot(context.Background(), "ten_1", nil)
	if err != nil {
		t.Fatalf("snapshot unexpected error = %v", err)
	}
	if snapshot[0].MetricsDefaulted || snapshot[0].SuccessRate != 1 || snapshot[0].LatencyP95Ms != 40 {
		t.Fatalf("alpha observed candidate = %+v", snapshot[0])
	}
	if snapshot[1].MetricsDefaulted || snapshot[1].SuccessRate != 0 || !snapshot[1].CircuitOpen || snapshot[1].Healthy {
		t.Fatalf("beta breaker candidate = %+v", snapshot[1])
	}
}

type fakeGateway struct {
	authorizeResult providerport.OperationResult
	authorizeErr    error
}

func (f fakeGateway) Authorize(context.Context, providerport.AuthorizeRequest) (providerport.OperationResult, error) {
	return f.authorizeResult, f.authorizeErr
}
func (f fakeGateway) Capture(context.Context, providerport.CaptureRequest) (providerport.OperationResult, error) {
	return providerport.OperationResult{}, nil
}
func (f fakeGateway) Cancel(context.Context, providerport.CancelRequest) (providerport.OperationResult, error) {
	return providerport.OperationResult{}, nil
}
func (f fakeGateway) Refund(context.Context, providerport.RefundRequest) (providerport.OperationResult, error) {
	return providerport.OperationResult{}, nil
}
func (f fakeGateway) GetStatus(context.Context, providerport.StatusRequest) (providerport.OperationResult, error) {
	return providerport.OperationResult{}, nil
}
func (f fakeGateway) Capabilities(context.Context) (providerport.Capabilities, error) {
	return providerport.Capabilities{}, nil
}

func TestObservedGatewayRecordsSuccessAndFailure(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tracker := NewHealthTracker(HealthConfig{Window: time.Minute, BreakerFailureThreshold: 1, Clock: func() time.Time { return now }})
	success := NewObservedGateway(fakeGateway{authorizeResult: providerport.OperationResult{Status: providerport.StatusSucceeded}}, tracker)
	if _, err := success.Authorize(context.Background(), providerport.AuthorizeRequest{ProviderID: "alpha-pay"}); err != nil {
		t.Fatalf("success authorize error = %v", err)
	}
	if metrics := tracker.Metrics("alpha-pay"); !metrics.HasTraffic || metrics.SuccessRate != 1 {
		t.Fatalf("success metrics = %+v", metrics)
	}
	failure := NewObservedGateway(fakeGateway{authorizeErr: errors.New("boom")}, tracker)
	if _, err := failure.Authorize(context.Background(), providerport.AuthorizeRequest{ProviderID: "beta-pay"}); err == nil {
		t.Fatal("failure authorize returned nil error")
	}
	if metrics := tracker.Metrics("beta-pay"); !metrics.HasTraffic || metrics.SuccessRate != 0 || !metrics.CircuitOpen {
		t.Fatalf("failure metrics = %+v", metrics)
	}
}
