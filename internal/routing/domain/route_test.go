package domain

import (
	"errors"
	"testing"
)

func baseCandidates() []Candidate {
	return []Candidate{
		{ProviderID: "beta-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 1_000_000, Healthy: true, SuccessRate: 0.99, LatencyP95Ms: 100, CostFixedMinor: 10, CostBps: 100},
		{ProviderID: "alpha-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 1_000_000, Healthy: true, SuccessRate: 0.95, LatencyP95Ms: 50, CostFixedMinor: 10, CostBps: 100},
		{ProviderID: "gamma-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 500_000, Healthy: false, SuccessRate: 1, LatencyP95Ms: 10, CostFixedMinor: 0, CostBps: 0},
	}
}

func TestRouteFiltersAndRanksDeterministically(t *testing.T) {
	policy := Policy{ID: "pol", Version: 1, Strategy: StrategyCost}
	input := RouteInput{Operation: "AUTHORIZE", Amount: Amount{MinorUnits: 100_000, Currency: "EUR"}, Candidates: baseCandidates()}
	first, err := Route(input, policy)
	if err != nil {
		t.Fatalf("Route() unexpected error = %v", err)
	}
	second, err := Route(input, policy)
	if err != nil {
		t.Fatalf("Route() second unexpected error = %v", err)
	}
	if first.ProviderID != "alpha-pay" || first.ProviderID != second.ProviderID {
		t.Fatalf("decisions = %+v / %+v, want alpha-pay deterministic tie-break", first, second)
	}
	if len(first.Ranked) != 2 || first.Ranked[0] != "alpha-pay" || first.Ranked[1] != "beta-pay" {
		t.Fatalf("ranked = %+v", first.Ranked)
	}
	if len(first.Excluded) != 1 || first.Excluded[0].ProviderID != "gamma-pay" || first.Excluded[0].Reason != "unhealthy" {
		t.Fatalf("excluded = %+v", first.Excluded)
	}

	latency, err := Route(input, Policy{ID: "pol", Version: 2, Strategy: StrategyLatency})
	if err != nil || latency.ProviderID != "alpha-pay" {
		t.Fatalf("latency decision = %+v, %v", latency, err)
	}
	success, err := Route(input, Policy{ID: "pol", Version: 3, Strategy: StrategySuccessRate})
	if err != nil || success.ProviderID != "beta-pay" {
		t.Fatalf("success decision = %+v, %v", success, err)
	}
}

func TestRouteExcludesUnsupportedAndRejectsEmpty(t *testing.T) {
	policy := Policy{ID: "pol", Version: 1, Strategy: StrategyCost}
	decision, err := Route(RouteInput{Operation: "AUTHORIZE", Amount: Amount{MinorUnits: 100, Currency: "JPY"}, Candidates: baseCandidates()}, policy)
	if !errors.Is(err, ErrNoEligibleProviders) || decision.ProviderID != "" || len(decision.Excluded) != 3 {
		t.Fatalf("unsupported currency decision = %+v, err = %v", decision, err)
	}
	decision, err = Route(RouteInput{Operation: "AUTHORIZE", Amount: Amount{MinorUnits: 900_000, Currency: "EUR"}, Candidates: baseCandidates()[:2]}, Policy{ID: "pol", Version: 1, Strategy: StrategyCost})
	if err != nil || decision.ProviderID != "alpha-pay" {
		t.Fatalf("limits decision = %+v, %v", decision, err)
	}
}
