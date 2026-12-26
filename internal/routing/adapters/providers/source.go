// Package providers adapts the provider registry to routing health snapshots.
package providers

import (
	"context"

	"github.com/ricardober93/nexo/internal/providers"
	"github.com/ricardober93/nexo/internal/routing/application"
	"github.com/ricardober93/nexo/internal/routing/domain"
)

// CapabilityLister lists configured provider capabilities.
type CapabilityLister interface {
	List(ctx context.Context) ([]providers.Capabilities, error)
}

// MetricsSource supplies observed health for one provider.
type MetricsSource interface {
	Metrics(providerID string) Metrics
}

// Defaults are the configured metrics used when a provider has no traffic in
// the observation window.
type Defaults struct {
	SuccessRate  float64
	LatencyP95Ms int
}

// Source implements routing.HealthSource over the provider registry and the
// observed health tracker.
type Source struct {
	lister   CapabilityLister
	metrics  MetricsSource
	defaults Defaults
}

// NewSource builds a health source from provider capabilities, observed
// metrics and configured no-traffic defaults.
func NewSource(lister CapabilityLister, metrics MetricsSource, defaults Defaults) *Source {
	return &Source{lister: lister, metrics: metrics, defaults: defaults}
}

// Snapshot returns candidates with observed metrics, circuit-breaker state and
// configured defaults when there is no traffic in the window.
func (s *Source) Snapshot(ctx context.Context, _ string, _ []string) ([]domain.Candidate, error) {
	caps, err := s.lister.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Candidate, 0, len(caps))
	for _, cap := range caps {
		candidate := domain.Candidate{
			ProviderID: cap.ProviderID, Currencies: cap.Currencies, Operations: cap.Operations,
			MinAmountMinor: cap.MinAmountMinor, MaxAmountMinor: cap.MaxAmountMinor,
			CostFixedMinor: cap.CostFixedMinor, CostBps: cap.CostBps,
			Healthy: true, SuccessRate: s.defaults.SuccessRate, LatencyP95Ms: s.defaults.LatencyP95Ms,
			MetricsDefaulted: true,
		}
		if s.metrics != nil {
			observed := s.metrics.Metrics(cap.ProviderID)
			if observed.HasTraffic {
				candidate.SuccessRate = observed.SuccessRate
				candidate.LatencyP95Ms = observed.LatencyP95Ms
				candidate.MetricsDefaulted = false
			}
			candidate.CircuitOpen = observed.CircuitOpen
			candidate.CircuitState = observed.CircuitState
			candidate.Healthy = !observed.CircuitOpen
		}
		if candidate.CircuitState == "" {
			if candidate.CircuitOpen {
				candidate.CircuitState = "OPEN"
			} else {
				candidate.CircuitState = "CLOSED"
			}
		}
		out = append(out, candidate)
	}
	return out, nil
}

// StaticSource exposes one provider for development without a registry.
type StaticSource struct{ ProviderID string }

// Snapshot returns a default candidate for the configured provider.
func (s StaticSource) Snapshot(_ context.Context, _ string, _ []string) ([]domain.Candidate, error) {
	return []domain.Candidate{{
		ProviderID: s.ProviderID, Currencies: []string{"EUR", "USD"},
		Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund},
		MinAmountMinor: 1, MaxAmountMinor: 1_000_000_000_000, Healthy: true, SuccessRate: 1,
		CircuitState: "CLOSED", MetricsDefaulted: true,
	}}, nil
}

var _ application.HealthSource = (*Source)(nil)
