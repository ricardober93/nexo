// Package payments adapts the payments application contract to reconciliation.
package payments

import (
	"context"
	"time"

	paymentsapplication "github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/reconciliation/application"
	"github.com/ricardober93/nexo/internal/reconciliation/domain"
)

// OperationLister lists internal operations through the payments contract.
type OperationLister interface {
	ListReconciliationOperations(ctx context.Context, tenantID, providerID string, from, to time.Time) ([]paymentsapplication.ReconciliationOperation, error)
}

// Source implements the reconciliation internal operations port.
type Source struct {
	lister OperationLister
}

// NewSource builds the internal operations source.
func NewSource(lister OperationLister) *Source {
	return &Source{lister: lister}
}

// ListInternalOperations maps payments operations to reconciliation domain
// operations.
func (s *Source) ListInternalOperations(ctx context.Context, tenantID, providerID string, from, to time.Time) ([]domain.InternalOperation, error) {
	ops, err := s.lister.ListReconciliationOperations(ctx, tenantID, providerID, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]domain.InternalOperation, 0, len(ops))
	for _, op := range ops {
		out = append(out, domain.InternalOperation{
			PaymentID:         op.PaymentID,
			ProviderID:        op.ProviderID,
			ProviderReference: op.ProviderReference,
			IdempotencyKey:    op.IdempotencyKey,
			Operation:         op.Operation,
			Status:            op.Status,
			Currency:          op.Currency,
			AmountMinor:       op.AmountMinor,
		})
	}
	return out, nil
}

var _ application.InternalOperationsSource = (*Source)(nil)
