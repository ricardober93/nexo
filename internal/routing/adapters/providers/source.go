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

// Source implements routing.HealthSource over the provider registry.
type Source struct{ lister CapabilityLister }

// NewSource builds a health source from provider capabilities.
func NewSource(lister CapabilityLister) *Source { return &Source{lister: lister} }

// Snapshot returns candidates with default observed metrics when there is no
// traffic in the window.
func (s *Source) Snapshot(ctx context.Context, _ string, _ []string) ([]domain.Candidate, error) {
	caps, err := s.lister.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Candidate, 0, len(caps))
	for _, cap := range caps {
		out = append(out, domain.Candidate{
			ProviderID: cap.ProviderID, Currencies: cap.Currencies, Operations: cap.Operations,
			MinAmountMinor: cap.MinAmountMinor, MaxAmountMinor: cap.MaxAmountMinor,
			Healthy: true, SuccessRate: 1, LatencyP95Ms: 0,
		})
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
	}}, nil
}

var _ application.HealthSource = (*Source)(nil)
