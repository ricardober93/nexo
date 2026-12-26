package domain

import (
	"errors"
	"strings"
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

func TestRouteFiltersAmountOperationCircuitAndExplainsDefaults(t *testing.T) {
	policy := Policy{ID: "pol", Version: 1, Strategy: StrategyCost}
	candidates := []Candidate{
		{ProviderID: "alpha-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 500_000, Healthy: true, SuccessRate: 1},
		{ProviderID: "beta-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 1_000_000, Healthy: true, SuccessRate: 1},
		{ProviderID: "gamma-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 1_000_000, Healthy: true, CircuitOpen: true, SuccessRate: 1},
	}
	decision, err := Route(RouteInput{Operation: "AUTHORIZE", Amount: Amount{MinorUnits: 900_000, Currency: "EUR"}, Candidates: candidates}, policy)
	if err != nil || decision.ProviderID != "beta-pay" {
		t.Fatalf("amount limit decision = %+v, %v; want beta-pay", decision, err)
	}
	reasons := map[string]string{}
	for _, excluded := range decision.Excluded {
		reasons[excluded.ProviderID] = excluded.Reason
	}
	if reasons["alpha-pay"] != "amount_out_of_limits" || reasons["gamma-pay"] != "circuit_open" {
		t.Fatalf("exclusion reasons = %+v", reasons)
	}

	operationDecision, err := Route(RouteInput{
		Operation: "CAPTURE", Amount: Amount{MinorUnits: 100, Currency: "EUR"},
		Candidates: []Candidate{{
			ProviderID: "alpha-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"},
			MinAmountMinor: 1, MaxAmountMinor: 1000, Healthy: true, SuccessRate: 1,
		}},
	}, policy)
	if !errors.Is(err, ErrNoEligibleProviders) || operationDecision.Operation != "CAPTURE" {
		t.Fatalf("operation decision = %+v, err = %v", operationDecision, err)
	}
	if len(operationDecision.Excluded) != 1 || operationDecision.Excluded[0].Reason != "operation_not_supported" {
		t.Fatalf("operation exclusions = %+v", operationDecision.Excluded)
	}

	defaultDecision, err := Route(RouteInput{
		Operation: "AUTHORIZE", Amount: Amount{MinorUnits: 100, Currency: "EUR"},
		Candidates: []Candidate{{
			ProviderID: "alpha-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"},
			MinAmountMinor: 1, MaxAmountMinor: 1000, Healthy: true, SuccessRate: 1, MetricsDefaulted: true,
		}},
	}, policy)
	if err != nil {
		t.Fatalf("defaults decision unexpected error = %v", err)
	}
	if !strings.Contains(defaultDecision.Explanation, "defaults [alpha-pay] (no traffic in window)") {
		t.Fatalf("explanation = %q, want defaults note", defaultDecision.Explanation)
	}
}

func TestRouteRanksByRealCostAndDeterministicTieBreak(t *testing.T) {
	policy := Policy{ID: "pol", Version: 1, Strategy: StrategyCost}
	amount := Amount{MinorUnits: 100_000, Currency: "EUR"}
	cheap := Candidate{ProviderID: "beta-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 1_000_000, Healthy: true, SuccessRate: 1, CostFixedMinor: 500}
	variable := Candidate{ProviderID: "alpha-pay", Currencies: []string{"EUR"}, Operations: []string{"AUTHORIZE"}, MinAmountMinor: 1, MaxAmountMinor: 1_000_000, Healthy: true, SuccessRate: 1, CostBps: 100}
	decision, err := Route(RouteInput{Operation: "AUTHORIZE", Amount: amount, Candidates: []Candidate{variable, cheap}}, policy)
	if err != nil || decision.ProviderID != "beta-pay" {
		t.Fatalf("cost decision = %+v, %v; want beta-pay (500 < 1000)", decision, err)
	}
	tieA := cheap
	tieA.ProviderID = "zeta-pay"
	tieB := cheap
	tieB.ProviderID = "alpha-pay"
	tie, err := Route(RouteInput{Operation: "AUTHORIZE", Amount: amount, Candidates: []Candidate{tieA, tieB}}, policy)
	if err != nil || tie.ProviderID != "alpha-pay" {
		t.Fatalf("tie decision = %+v, %v; want alpha-pay", tie, err)
	}
}
