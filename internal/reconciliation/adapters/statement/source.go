// Package statement adapts the providers StatementClient to reconciliation.
package statement

import (
	"context"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
	"github.com/ricardober93/nexo/internal/reconciliation/application"
	"github.com/ricardober93/nexo/internal/reconciliation/domain"
)

// Source implements the reconciliation statement port over providers.
type Source struct {
	client providers.StatementClient
}

// NewSource builds a statement source.
func NewSource(client providers.StatementClient) *Source {
	return &Source{client: client}
}

// Statement fetches and maps a provider statement.
func (s *Source) Statement(ctx context.Context, providerID string, from, to time.Time) ([]domain.ExternalOperation, error) {
	lines, err := s.client.Statement(ctx, providerID, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]domain.ExternalOperation, 0, len(lines))
	for _, line := range lines {
		out = append(out, domain.ExternalOperation{
			ProviderID:        providerID,
			ProviderReference: line.ProviderReference,
			IdempotencyKey:    line.IdempotencyKey,
			Operation:         line.Operation,
			Status:            line.Status,
			Currency:          line.Currency,
			AmountMinor:       line.AmountMinor,
			OccurredAt:        line.OccurredAt.UTC(),
		})
	}
	return out, nil
}

var _ application.StatementSource = (*Source)(nil)
