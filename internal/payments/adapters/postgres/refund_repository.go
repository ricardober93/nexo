package paymentpostgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/payments/adapters/postgres/paymentstore"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// RefundRepository persists refunds over PostgreSQL.
type RefundRepository struct {
	pool *pgxpool.Pool
}

// NewRefundRepository builds a repository over a pgx pool.
func NewRefundRepository(pool *pgxpool.Pool) *RefundRepository {
	return &RefundRepository{pool: pool}
}

func (r *RefundRepository) queries(ctx context.Context) *paymentstore.Queries {
	return paymentstore.New(postgres.Querier(ctx, r.pool))
}

// Create inserts a new refund.
func (r *RefundRepository) Create(ctx context.Context, refund domain.Refund) error {
	if err := postgres.RequireTenant(refund.TenantID); err != nil {
		return err
	}
	err := r.queries(ctx).CreateRefund(ctx, paymentstore.CreateRefundParams{
		ID:                refund.ID,
		TenantID:          refund.TenantID,
		PaymentID:         refund.PaymentID,
		ProviderID:        refund.ProviderID,
		AmountMinor:       refund.Amount.MinorUnits,
		Currency:          string(refund.Amount.Currency),
		Status:            string(refund.Status),
		ProviderReference: refund.ProviderReference,
		FailureClass:      string(refund.FailureClass),
		Reason:            refund.Reason,
		CreatedAt:         refund.CreatedAt,
		UpdatedAt:         refund.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("create refund: %w", err)
	}
	return nil
}

// Get returns a refund scoped to its tenant.
func (r *RefundRepository) Get(ctx context.Context, tenantID, id string) (domain.Refund, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Refund{}, err
	}
	row, err := r.queries(ctx).GetRefund(ctx, paymentstore.GetRefundParams{TenantID: tenantID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Refund{}, application.ErrRefundNotFound
	}
	if err != nil {
		return domain.Refund{}, fmt.Errorf("get refund: %w", err)
	}
	return toDomainRefund(row), nil
}

// GetForUpdate locks and returns a refund inside the current transaction.
func (r *RefundRepository) GetForUpdate(ctx context.Context, tenantID, id string) (domain.Refund, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Refund{}, err
	}
	row, err := r.queries(ctx).GetRefundForUpdate(ctx, paymentstore.GetRefundForUpdateParams{TenantID: tenantID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Refund{}, application.ErrRefundNotFound
	}
	if err != nil {
		return domain.Refund{}, fmt.Errorf("lock refund: %w", err)
	}
	return toDomainRefund(row), nil
}

// Update persists the outcome of a refund.
func (r *RefundRepository) Update(ctx context.Context, refund domain.Refund) error {
	if err := postgres.RequireTenant(refund.TenantID); err != nil {
		return err
	}
	affected, err := r.queries(ctx).UpdateRefund(ctx, paymentstore.UpdateRefundParams{
		TenantID:          refund.TenantID,
		ID:                refund.ID,
		Status:            string(refund.Status),
		ProviderReference: refund.ProviderReference,
		FailureClass:      string(refund.FailureClass),
		UpdatedAt:         refund.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("update refund: %w", err)
	}
	if affected == 0 {
		return application.ErrRefundNotFound
	}
	return nil
}

// ListByPayment returns a chronological page of refunds for a payment.
func (r *RefundRepository) ListByPayment(ctx context.Context, tenantID, paymentID string, after *application.RefundCursor, limit int) ([]domain.Refund, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	q := r.queries(ctx)
	var (
		rows []paymentstore.PaymentsRefund
		err  error
	)
	if after != nil {
		rows, err = q.ListRefundsByPaymentAfter(ctx, paymentstore.ListRefundsByPaymentAfterParams{
			TenantID:  tenantID,
			PaymentID: paymentID,
			AfterAt:   after.CreatedAt,
			AfterID:   after.ID,
			Limit:     int32(limit),
		})
	} else {
		rows, err = q.ListRefundsByPayment(ctx, paymentstore.ListRefundsByPaymentParams{
			TenantID:  tenantID,
			PaymentID: paymentID,
			Limit:     int32(limit),
		})
	}
	if err != nil {
		return nil, fmt.Errorf("list refunds: %w", err)
	}
	out := make([]domain.Refund, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainRefund(row))
	}
	return out, nil
}

// ListOpenRefunds returns PROCESSING and UNKNOWN refunds across tenants for the
// recovery worker. Like the expired-idempotency claim, it runs without tenant
// context; the worker role is expected to bypass RLS in least-privilege
// deployments.
func (r *RefundRepository) ListOpenRefunds(ctx context.Context, limit int) ([]domain.Refund, error) {
	rows, err := r.queries(ctx).ListOpenRefunds(ctx, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list open refunds: %w", err)
	}
	out := make([]domain.Refund, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainRefund(row))
	}
	return out, nil
}

// ListSucceededByPayment returns settled refunds in chronological order.
func (r *RefundRepository) ListSucceededByPayment(ctx context.Context, tenantID, paymentID string) ([]domain.Refund, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	rows, err := r.queries(ctx).ListSucceededRefundsByPayment(ctx, paymentstore.ListSucceededRefundsByPaymentParams{
		TenantID:  tenantID,
		PaymentID: paymentID,
	})
	if err != nil {
		return nil, fmt.Errorf("list succeeded refunds: %w", err)
	}
	out := make([]domain.Refund, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainRefund(row))
	}
	return out, nil
}
