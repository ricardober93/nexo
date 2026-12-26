package paymentpostgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/payments/adapters/postgres/paymentstore"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// AttemptRepository persists provider attempts.
type AttemptRepository struct {
	pool *pgxpool.Pool
}

// NewAttemptRepository builds a repository over a pgx pool.
func NewAttemptRepository(pool *pgxpool.Pool) *AttemptRepository {
	return &AttemptRepository{pool: pool}
}

func (r *AttemptRepository) queries(ctx context.Context) *paymentstore.Queries {
	return paymentstore.New(postgres.Querier(ctx, r.pool))
}

// Create inserts a new PENDING attempt.
func (r *AttemptRepository) Create(ctx context.Context, a domain.PaymentAttempt) error {
	if err := postgres.RequireTenant(a.TenantID); err != nil {
		return err
	}
	err := r.queries(ctx).CreateAttempt(ctx, paymentstore.CreateAttemptParams{
		ID:                a.ID,
		TenantID:          a.TenantID,
		PaymentID:         a.PaymentID,
		ProviderID:        a.ProviderID,
		Operation:         string(a.Operation),
		Status:            string(a.Status),
		ProviderReference: a.ProviderReference,
		FailureClass:      string(a.FailureClass),
		CreatedAt:         a.CreatedAt,
		UpdatedAt:         a.UpdatedAt,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return fmt.Errorf("%w: an active attempt already exists for this payment", application.ErrVersionConflict)
		}
		return fmt.Errorf("create attempt: %w", err)
	}
	return nil
}

// GetForUpdate locks and returns an attempt inside the current transaction.
func (r *AttemptRepository) GetForUpdate(ctx context.Context, tenantID, id string) (domain.PaymentAttempt, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.PaymentAttempt{}, err
	}
	row, err := r.queries(ctx).GetAttemptForUpdate(ctx, paymentstore.GetAttemptForUpdateParams{TenantID: tenantID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PaymentAttempt{}, application.ErrAttemptNotFound
	}
	if err != nil {
		return domain.PaymentAttempt{}, fmt.Errorf("lock attempt: %w", err)
	}
	return toDomainAttempt(row), nil
}

// Update stores the outcome of an attempt.
func (r *AttemptRepository) Update(ctx context.Context, a domain.PaymentAttempt) error {
	if err := postgres.RequireTenant(a.TenantID); err != nil {
		return err
	}
	affected, err := r.queries(ctx).UpdateAttempt(ctx, paymentstore.UpdateAttemptParams{
		TenantID:          a.TenantID,
		ID:                a.ID,
		Status:            string(a.Status),
		ProviderReference: a.ProviderReference,
		FailureClass:      string(a.FailureClass),
		UpdatedAt:         a.UpdatedAt,
	})
	if err != nil {
		return fmt.Errorf("update attempt: %w", err)
	}
	if affected == 0 {
		return application.ErrAttemptNotFound
	}
	return nil
}

// LatestByPayment returns the most recent attempt of a payment.
func (r *AttemptRepository) LatestByPayment(ctx context.Context, tenantID, paymentID string) (domain.PaymentAttempt, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.PaymentAttempt{}, err
	}
	row, err := r.queries(ctx).GetLatestAttemptByPayment(ctx, paymentstore.GetLatestAttemptByPaymentParams{
		TenantID:  tenantID,
		PaymentID: paymentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PaymentAttempt{}, application.ErrAttemptNotFound
	}
	if err != nil {
		return domain.PaymentAttempt{}, fmt.Errorf("get latest attempt: %w", err)
	}
	return toDomainAttempt(row), nil
}

// AuthorizationProvider returns the provider of the successful authorization
// attempt of a payment.
func (r *AttemptRepository) AuthorizationProvider(ctx context.Context, tenantID, paymentID string) (string, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return "", err
	}
	var providerID string
	err := postgres.Querier(ctx, r.pool).QueryRow(ctx, `
		SELECT provider_id FROM payments_attempts
		WHERE tenant_id = $1 AND payment_id = $2 AND operation = 'AUTHORIZE' AND status = 'SUCCEEDED'
		ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID, paymentID).Scan(&providerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", application.ErrAttemptNotFound
	}
	if err != nil {
		return "", fmt.Errorf("get authorization provider: %w", err)
	}
	return providerID, nil
}

// ListByPayment returns attempts ordered chronologically using keyset pagination.
func (r *AttemptRepository) ListByPayment(ctx context.Context, tenantID, paymentID string, after *application.AttemptCursor, limit int) ([]domain.PaymentAttempt, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	q := r.queries(ctx)
	var (
		rows []paymentstore.PaymentsAttempt
		err  error
	)
	if after == nil {
		rows, err = q.ListAttempts(ctx, paymentstore.ListAttemptsParams{
			TenantID:  tenantID,
			PaymentID: paymentID,
			Limit:     int32(limit),
		})
	} else {
		rows, err = q.ListAttemptsAfter(ctx, paymentstore.ListAttemptsAfterParams{
			TenantID:  tenantID,
			PaymentID: paymentID,
			Column3:   after.CreatedAt,
			Column4:   after.ID,
			Limit:     int32(limit),
		})
	}
	if err != nil {
		return nil, fmt.Errorf("list attempts: %w", err)
	}
	out := make([]domain.PaymentAttempt, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainAttempt(row))
	}
	return out, nil
}
