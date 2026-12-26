package paymentpostgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/payments/adapters/postgres/paymentstore"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// ReconciliationRepository lists internal payment and refund operations through
// the payments module contract.
type ReconciliationRepository struct {
	pool *pgxpool.Pool
}

// NewReconciliationRepository builds the reconciliation source over PostgreSQL.
func NewReconciliationRepository(pool *pgxpool.Pool) *ReconciliationRepository {
	return &ReconciliationRepository{pool: pool}
}

// ListReconciliationOperations returns provider operations and refunds in the
// inclusive period, scoped to tenant and provider.
func (r *ReconciliationRepository) ListReconciliationOperations(ctx context.Context, tenantID, providerID string, from, to time.Time) ([]application.ReconciliationOperation, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	q := postgres.Querier(ctx, r.pool)
	queries := paymentstore.New(q)
	ops, err := queries.ListReconciliationProviderOperations(ctx, paymentstore.ListReconciliationProviderOperationsParams{
		TenantID:    tenantID,
		ProviderID:  providerID,
		StartedAt:   from.UTC(),
		StartedAt_2: to.UTC(),
	})
	if err != nil {
		return nil, fmt.Errorf("list reconciliation provider operations: %w", err)
	}
	refunds, err := queries.ListReconciliationRefunds(ctx, paymentstore.ListReconciliationRefundsParams{
		TenantID:    tenantID,
		ProviderID:  providerID,
		CreatedAt:   from.UTC(),
		CreatedAt_2: to.UTC(),
	})
	if err != nil {
		return nil, fmt.Errorf("list reconciliation refunds: %w", err)
	}
	out := make([]application.ReconciliationOperation, 0, len(ops)+len(refunds))
	for _, op := range ops {
		out = append(out, application.ReconciliationOperation{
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
	for _, refund := range refunds {
		out = append(out, application.ReconciliationOperation{
			PaymentID:         refund.PaymentID,
			ProviderID:        refund.ProviderID,
			ProviderReference: refund.ProviderReference,
			IdempotencyKey:    refund.IdempotencyKey,
			Operation:         refund.Operation,
			Status:            refund.Status,
			Currency:          refund.Currency,
			AmountMinor:       refund.AmountMinor,
		})
	}
	return out, nil
}

var _ application.ReconciliationSource = (*ReconciliationRepository)(nil)
