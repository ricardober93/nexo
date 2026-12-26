// Package domain contains the deterministic routing rules. It has no
// infrastructure dependencies.
package domain

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Strategy is the ranking strategy of a routing policy.
type Strategy string

const (
	StrategyCost        Strategy = "COST"
	StrategyLatency     Strategy = "LATENCY"
	StrategySuccessRate Strategy = "SUCCESS_RATE"
)

// PolicyStatus is the lifecycle state of a routing policy version.
type PolicyStatus string

const (
	PolicyDraft    PolicyStatus = "DRAFT"
	PolicyActive   PolicyStatus = "ACTIVE"
	PolicyArchived PolicyStatus = "ARCHIVED"
)

var (
	ErrNoEligibleProviders = errors.New("no eligible providers")
	ErrInvalidArgument     = errors.New("invalid argument")
)

// Policy is one immutable version of a tenant routing policy.
type Policy struct {
	ID               string
	TenantID         string
	Version          int
	Status           PolicyStatus
	Strategy         Strategy
	AllowedProviders []string
	MinSuccessRate   float64
	MaxLatencyP95Ms  int
	CreatedAt        time.Time
	ActivatedAt      *time.Time
}

// Amount is an integer money amount in minor units.
type Amount struct {
	MinorUnits int64
	Currency   string
}

// Candidate is one provider snapshot considered by the route.
type Candidate struct {
	ProviderID     string
	Currencies     []string
	Operations     []string
	MinAmountMinor int64
	MaxAmountMinor int64
	Healthy        bool
	CircuitOpen    bool
	CircuitState   string
	// MetricsDefaulted reports that no traffic was observed in the window and
	// the configured default success rate and latency were used.
	MetricsDefaulted bool
	SuccessRate      float64
	LatencyP95Ms     int
	CostFixedMinor   int64
	CostBps          int64
}

// ProviderHealth is the dashboard-facing health snapshot of one provider.
type ProviderHealth struct {
	ProviderID       string
	Healthy          bool
	BreakerState     string
	Reason           string
	SuccessRate      float64
	LatencyP95Ms     int
	MetricsDefaulted bool
}

// RouteInput is the deterministic input of a routing decision.
type RouteInput struct {
	TenantID           string
	PaymentID          string
	Operation          string
	Amount             Amount
	RequiredOperations []string
	Candidates         []Candidate
}

// Exclusion explains why a candidate was discarded.
type Exclusion struct {
	ProviderID string
	Reason     string
}

// Decision is the persisted explanation of a routing decision.
type Decision struct {
	Operation     string
	ProviderID    string
	PolicyID      string
	PolicyVersion int
	Ranked        []string
	Excluded      []Exclusion
	Explanation   string
}

// Route filters and ranks candidates deterministically.
func Route(input RouteInput, policy Policy) (Decision, error) {
	if input.Amount.Currency == "" || input.Operation == "" {
		return Decision{}, fmt.Errorf("%w: amount currency and operation are required", ErrInvalidArgument)
	}
	if policy.Strategy != StrategyCost && policy.Strategy != StrategyLatency && policy.Strategy != StrategySuccessRate {
		return Decision{}, fmt.Errorf("%w: unsupported strategy %q", ErrInvalidArgument, policy.Strategy)
	}
	required := append([]string{input.Operation}, input.RequiredOperations...)
	allowed := map[string]bool{}
	for _, id := range policy.AllowedProviders {
		allowed[strings.TrimSpace(id)] = true
	}
	eligible := make([]Candidate, 0, len(input.Candidates))
	excluded := make([]Exclusion, 0)
	defaulted := make([]string, 0)
	for _, c := range input.Candidates {
		if c.MetricsDefaulted {
			defaulted = append(defaulted, c.ProviderID)
		}
		reason := exclusionReason(c, allowed, required, input.Amount, policy)
		if reason != "" {
			excluded = append(excluded, Exclusion{ProviderID: c.ProviderID, Reason: reason})
			continue
		}
		eligible = append(eligible, c)
	}
	if len(eligible) == 0 {
		return Decision{
			Operation: input.Operation, PolicyID: policy.ID, PolicyVersion: policy.Version,
			Ranked: []string{}, Excluded: excluded,
			Explanation: formatExplanation(policy, input.Operation, "", nil, excluded, defaulted),
		}, ErrNoEligibleProviders
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		switch policy.Strategy {
		case StrategyCost:
			ca, cb := cost(a, input.Amount.MinorUnits), cost(b, input.Amount.MinorUnits)
			if ca != cb {
				return ca < cb
			}
		case StrategyLatency:
			if a.LatencyP95Ms != b.LatencyP95Ms {
				return a.LatencyP95Ms < b.LatencyP95Ms
			}
		case StrategySuccessRate:
			if a.SuccessRate != b.SuccessRate {
				return a.SuccessRate > b.SuccessRate
			}
		}
		return a.ProviderID < b.ProviderID
	})
	ranked := make([]string, 0, len(eligible))
	for _, c := range eligible {
		ranked = append(ranked, c.ProviderID)
	}
	selected := eligible[0]
	return Decision{
		Operation: input.Operation, ProviderID: selected.ProviderID,
		PolicyID: policy.ID, PolicyVersion: policy.Version,
		Ranked: ranked, Excluded: excluded,
		Explanation: formatExplanation(policy, input.Operation, selected.ProviderID, ranked, excluded, defaulted),
	}, nil
}

func formatExplanation(policy Policy, operation, selected string, ranked []string, excluded []Exclusion, defaulted []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "policy %s v%d strategy %s operation %s", policy.ID, policy.Version, policy.Strategy, operation)
	if selected == "" {
		b.WriteString(": no eligible providers")
	} else {
		fmt.Fprintf(&b, " selected %s; ranked [%s]", selected, strings.Join(ranked, ","))
	}
	fmt.Fprintf(&b, "; excluded [%s]", formatExclusions(excluded))
	if len(defaulted) > 0 {
		fmt.Fprintf(&b, "; defaults [%s] (no traffic in window)", strings.Join(defaulted, ","))
	}
	return b.String()
}

func exclusionReason(c Candidate, allowed map[string]bool, required []string, amount Amount, policy Policy) string {
	if len(allowed) > 0 && !allowed[c.ProviderID] {
		return "not_allowed_by_policy"
	}
	if c.CircuitOpen {
		return "circuit_open"
	}
	if !c.Healthy {
		return "unhealthy"
	}
	if !contains(c.Currencies, amount.Currency) {
		return "currency_not_supported"
	}
	for _, op := range required {
		if !contains(c.Operations, op) {
			return "operation_not_supported"
		}
	}
	if amount.MinorUnits < c.MinAmountMinor || (c.MaxAmountMinor > 0 && amount.MinorUnits > c.MaxAmountMinor) {
		return "amount_out_of_limits"
	}
	if policy.MinSuccessRate > 0 && c.SuccessRate < policy.MinSuccessRate {
		return "success_rate_below_minimum"
	}
	if policy.MaxLatencyP95Ms > 0 && c.LatencyP95Ms > policy.MaxLatencyP95Ms {
		return "latency_above_maximum"
	}
	return ""
}

func cost(c Candidate, amountMinor int64) int64 {
	return c.CostFixedMinor + amountMinor*c.CostBps/10000
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func formatExclusions(excluded []Exclusion) string {
	parts := make([]string, 0, len(excluded))
	for _, e := range excluded {
		parts = append(parts, e.ProviderID+":"+e.Reason)
	}
	return strings.Join(parts, ",")
}
