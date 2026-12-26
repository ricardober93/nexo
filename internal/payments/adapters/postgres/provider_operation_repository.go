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
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// ProviderOperationRepository persists provider operation records.
type ProviderOperationRepository struct {
	pool *pgxpool.Pool
}

// NewProviderOperationRepository builds a repository over a pgx pool.
func NewProviderOperationRepository(pool *pgxpool.Pool) *ProviderOperationRepository {
	return &ProviderOperationRepository{pool: pool}
}

func (r *ProviderOperationRepository) queries(ctx context.Context) *paymentstore.Queries {
	return paymentstore.New(postgres.Querier(ctx, r.pool))
}

// Create inserts a new PENDING provider operation.
func (r *ProviderOperationRepository) Create(ctx context.Context, op application.ProviderOperation) error {
	if err := postgres.RequireTenant(op.TenantID); err != nil {
		return err
	}
	err := r.queries(ctx).CreateProviderOperation(ctx, paymentstore.CreateProviderOperationParams{
		ID:                op.ID,
		TenantID:          op.TenantID,
		PaymentID:         op.PaymentID,
		AttemptID:         op.AttemptID,
		ProviderID:        op.ProviderID,
		Type:              string(op.Type),
		IdempotencyKey:    op.IdempotencyKey,
		RequestHash:       op.RequestHash[:],
		State:             string(op.State),
		ProviderReference: op.ProviderReference,
		ErrorClass:        op.ErrorClass,
		StartedAt:         op.StartedAt,
		FinishedAt:        op.FinishedAt,
	})
	if err != nil {
		return fmt.Errorf("create provider operation: %w", err)
	}
	return nil
}

// FinishByAttempt records the outcome of the provider operation of an attempt.
// Missing rows are tolerated so in-flight attempts created before this record
// existed can still settle.
func (r *ProviderOperationRepository) FinishByAttempt(ctx context.Context, tenantID, attemptID string, state application.ProviderOperationState, providerReference, errorClass string, finishedAt time.Time) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	_, err := r.queries(ctx).FinishProviderOperationByAttempt(ctx, paymentstore.FinishProviderOperationByAttemptParams{
		TenantID:          tenantID,
		AttemptID:         attemptID,
		State:             string(state),
		ProviderReference: providerReference,
		ErrorClass:        errorClass,
		FinishedAt:        &finishedAt,
	})
	if err != nil {
		return fmt.Errorf("finish provider operation: %w", err)
	}
	return nil
}

// GetByAttempt returns the provider operation of an attempt.
func (r *ProviderOperationRepository) GetByAttempt(ctx context.Context, tenantID, attemptID string) (application.ProviderOperation, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return application.ProviderOperation{}, err
	}
	row, err := r.queries(ctx).GetProviderOperationByAttempt(ctx, paymentstore.GetProviderOperationByAttemptParams{
		TenantID:  tenantID,
		AttemptID: attemptID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return application.ProviderOperation{}, application.ErrProviderOperationNotFound
	}
	if err != nil {
		return application.ProviderOperation{}, fmt.Errorf("get provider operation: %w", err)
	}
	return toDomainProviderOperation(row), nil
}

// ListByPayment returns the provider operations of a payment in chronological
// order, scoped to its tenant.
func (r *ProviderOperationRepository) ListByPayment(ctx context.Context, tenantID, paymentID string) ([]application.ProviderOperation, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	rows, err := r.queries(ctx).ListProviderOperationsByPayment(ctx, paymentstore.ListProviderOperationsByPaymentParams{
		TenantID:  tenantID,
		PaymentID: paymentID,
	})
	if err != nil {
		return nil, fmt.Errorf("list provider operations: %w", err)
	}
	out := make([]application.ProviderOperation, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainProviderOperation(row))
	}
	return out, nil
}
