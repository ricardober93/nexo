// Package paymentpostgres implements the payment repositories declared by the
// application layer over PostgreSQL.
package paymentpostgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/payments/adapters/postgres/paymentstore"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// PaymentRepository persists payment intents.
type PaymentRepository struct {
	pool *pgxpool.Pool
}

// NewPaymentRepository builds a repository over a pgx pool.
func NewPaymentRepository(pool *pgxpool.Pool) *PaymentRepository {
	return &PaymentRepository{pool: pool}
}

func (r *PaymentRepository) queries(ctx context.Context) *paymentstore.Queries {
	return paymentstore.New(postgres.Querier(ctx, r.pool))
}

// Create inserts a new payment intent.
func (r *PaymentRepository) Create(ctx context.Context, p domain.PaymentIntent) error {
	if err := postgres.RequireTenant(p.TenantID); err != nil {
		return err
	}
	err := r.queries(ctx).CreatePayment(ctx, paymentstore.CreatePaymentParams{
		ID:                    p.ID,
		TenantID:              p.TenantID,
		MerchantID:            p.MerchantID,
		AmountMinor:           p.Amount.MinorUnits,
		Currency:              string(p.Amount.Currency),
		Status:                string(p.Status),
		CapturedMinor:         p.CapturedAmount.MinorUnits,
		RefundedMinor:         p.RefundedAmount.MinorUnits,
		RefundedReservedMinor: p.RefundedReservedAmount.MinorUnits,
		PendingOperation:      string(p.PendingOperation),
		PendingAttemptID:      p.PendingAttemptID,
		Reference:             p.Reference,
		Version:               p.Version,
		CreatedAt:             p.CreatedAt,
		UpdatedAt:             p.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("create payment: %w", err)
	}
	return nil
}

// Get returns a payment scoped to its tenant.
func (r *PaymentRepository) Get(ctx context.Context, tenantID, id string) (domain.PaymentIntent, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.PaymentIntent{}, err
	}
	row, err := r.queries(ctx).GetPayment(ctx, paymentstore.GetPaymentParams{TenantID: tenantID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PaymentIntent{}, application.ErrPaymentNotFound
	}
	if err != nil {
		return domain.PaymentIntent{}, fmt.Errorf("get payment: %w", err)
	}
	return toDomainPaymentFromGet(row), nil
}

// GetForUpdate locks and returns a payment inside the current transaction.
func (r *PaymentRepository) GetForUpdate(ctx context.Context, tenantID, id string) (domain.PaymentIntent, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.PaymentIntent{}, err
	}
	row, err := r.queries(ctx).GetPaymentForUpdate(ctx, paymentstore.GetPaymentForUpdateParams{TenantID: tenantID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PaymentIntent{}, application.ErrPaymentNotFound
	}
	if err != nil {
		return domain.PaymentIntent{}, fmt.Errorf("lock payment: %w", err)
	}
	return toDomainPaymentFromGetForUpdate(row), nil
}

// Update applies an optimistic-concurrency update.
func (r *PaymentRepository) Update(ctx context.Context, p domain.PaymentIntent, expectedVersion int64) error {
	if err := postgres.RequireTenant(p.TenantID); err != nil {
		return err
	}
	affected, err := r.queries(ctx).UpdatePayment(ctx, paymentstore.UpdatePaymentParams{
		TenantID:              p.TenantID,
		ID:                    p.ID,
		Status:                string(p.Status),
		CapturedMinor:         p.CapturedAmount.MinorUnits,
		RefundedMinor:         p.RefundedAmount.MinorUnits,
		RefundedReservedMinor: p.RefundedReservedAmount.MinorUnits,
		PendingOperation:      string(p.PendingOperation),
		PendingAttemptID:      p.PendingAttemptID,
		Version:               p.Version,
		UpdatedAt:             p.UpdatedAt,
		Version_2:             expectedVersion,
	})
	if err != nil {
		return fmt.Errorf("update payment: %w", err)
	}
	if affected == 0 {
		return application.ErrVersionConflict
	}
	return nil
}

// ReserveRefund atomically reserves part of the captured amount with a
// conditional UPDATE, so concurrent refunds cannot exceed captured_minor.
func (r *PaymentRepository) ReserveRefund(ctx context.Context, tenantID, paymentID string, amount domain.Money, now time.Time) (domain.PaymentIntent, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.PaymentIntent{}, err
	}
	row, err := r.queries(ctx).ReservePaymentRefund(ctx, paymentstore.ReservePaymentRefundParams{
		TenantID:              tenantID,
		ID:                    paymentID,
		RefundedReservedMinor: amount.MinorUnits,
		UpdatedAt:             now.UTC(),
		Currency:              string(amount.Currency),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		payment, getErr := r.Get(ctx, tenantID, paymentID)
		if getErr != nil {
			return domain.PaymentIntent{}, getErr
		}
		if payment.Status != domain.PaymentCaptured && payment.Status != domain.PaymentPartiallyRefunded {
			return domain.PaymentIntent{}, fmt.Errorf("%w: cannot reserve a refund on a payment in status %s", domain.ErrInvalidTransition, payment.Status)
		}
		if payment.CapturedAmount.Currency != amount.Currency {
			return domain.PaymentIntent{}, fmt.Errorf("%w: refund currency %s does not match captured currency %s", domain.ErrCurrencyMismatch, amount.Currency, payment.CapturedAmount.Currency)
		}
		available := payment.CapturedAmount.MinorUnits - payment.RefundedAmount.MinorUnits - payment.RefundedReservedAmount.MinorUnits
		return domain.PaymentIntent{}, fmt.Errorf("%w: refund of %d exceeds available captured amount %d", domain.ErrInsufficientAmount, amount.MinorUnits, available)
	}
	if err != nil {
		return domain.PaymentIntent{}, fmt.Errorf("reserve payment refund: %w", err)
	}
	return toDomainPaymentFromReserveRefund(row), nil
}

// List returns a tenant-scoped page of payments ordered by created_at DESC,
// id DESC using keyset pagination.
func (r *PaymentRepository) List(ctx context.Context, tenantID string, filter application.PaymentFilter, after *application.PaymentCursor, limit int) ([]domain.PaymentIntent, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	q := r.queries(ctx)
	if after == nil {
		rows, err := q.ListPayments(ctx, paymentstore.ListPaymentsParams{
			TenantID:    tenantID,
			Status:      filter.Status,
			MerchantID:  filter.MerchantID,
			CreatedFrom: filter.CreatedFrom,
			CreatedTo:   filter.CreatedTo,
			Limit:       int32(limit),
		})
		if err != nil {
			return nil, fmt.Errorf("list payments: %w", err)
		}
		out := make([]domain.PaymentIntent, 0, len(rows))
		for _, row := range rows {
			out = append(out, toDomainPaymentFromList(row))
		}
		return out, nil
	}
	rows, err := q.ListPaymentsAfter(ctx, paymentstore.ListPaymentsAfterParams{
		TenantID:    tenantID,
		Status:      filter.Status,
		MerchantID:  filter.MerchantID,
		CreatedFrom: filter.CreatedFrom,
		CreatedTo:   filter.CreatedTo,
		CursorAt:    after.CreatedAt,
		CursorID:    after.ID,
		Limit:       int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list payments after cursor: %w", err)
	}
	out := make([]domain.PaymentIntent, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainPaymentFromListAfter(row))
	}
	return out, nil
}

// ConfirmedStats aggregates confirmed payments in the given window.
func (r *PaymentRepository) ConfirmedStats(ctx context.Context, tenantID, merchantID, currency string, from, to time.Time) (int64, int64, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return 0, 0, err
	}
	row, err := r.queries(ctx).ConfirmedPaymentStats(ctx, paymentstore.ConfirmedPaymentStatsParams{
		TenantID: tenantID, MerchantID: merchantID, Currency: currency, CreatedAt: from.UTC(), CreatedAt_2: to.UTC(),
	})
	if err != nil {
		return 0, 0, fmt.Errorf("confirmed payment stats: %w", err)
	}
	return row.PaymentCount, row.AmountMinor, nil
}
