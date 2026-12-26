package paymentpostgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/payments/adapters/postgres/paymentstore"
	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// HistoryRepository appends immutable payment status transitions.
type HistoryRepository struct {
	pool *pgxpool.Pool
}

// NewHistoryRepository builds a repository over a pgx pool.
func NewHistoryRepository(pool *pgxpool.Pool) *HistoryRepository {
	return &HistoryRepository{pool: pool}
}

// Append inserts one status transition.
func (r *HistoryRepository) Append(ctx context.Context, t domain.StatusTransition) error {
	if err := postgres.RequireTenant(t.TenantID); err != nil {
		return err
	}
	q := paymentstore.New(postgres.Querier(ctx, r.pool))
	err := q.AppendStatusHistory(ctx, paymentstore.AppendStatusHistoryParams{
		ID:         t.ID,
		TenantID:   t.TenantID,
		PaymentID:  t.PaymentID,
		AttemptID:  t.AttemptID,
		FromStatus: string(t.From),
		ToStatus:   string(t.To),
		Reason:     t.Reason,
		OccurredAt: t.OccurredAt,
	})
	if err != nil {
		return fmt.Errorf("append status history: %w", err)
	}
	return nil
}

// ListByPayment returns the immutable status transitions of a payment in
// chronological order, scoped to its tenant.
func (r *HistoryRepository) ListByPayment(ctx context.Context, tenantID, paymentID string) ([]domain.StatusTransition, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	rows, err := paymentstore.New(postgres.Querier(ctx, r.pool)).ListStatusHistory(ctx, paymentstore.ListStatusHistoryParams{
		TenantID:  tenantID,
		PaymentID: paymentID,
	})
	if err != nil {
		return nil, fmt.Errorf("list status history: %w", err)
	}
	out := make([]domain.StatusTransition, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.StatusTransition{
			ID:         row.ID,
			TenantID:   row.TenantID,
			PaymentID:  row.PaymentID,
			AttemptID:  row.AttemptID,
			From:       domain.PaymentStatus(row.FromStatus),
			To:         domain.PaymentStatus(row.ToStatus),
			Reason:     row.Reason,
			OccurredAt: row.OccurredAt.UTC(),
		})
	}
	return out, nil
}
