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

const idempotencyPollInterval = 25 * time.Millisecond

// IdempotencyStore implements application.IdempotencyStore over PostgreSQL.
type IdempotencyStore struct {
	pool *pgxpool.Pool
}

// NewIdempotencyStore builds the store over a pgx pool.
func NewIdempotencyStore(pool *pgxpool.Pool) *IdempotencyStore {
	return &IdempotencyStore{pool: pool}
}

func (s *IdempotencyStore) queries(ctx context.Context) *paymentstore.Queries {
	return paymentstore.New(postgres.Querier(ctx, s.pool))
}

// Reserve inserts an IN_PROGRESS record or returns the existing one when the
// composite primary key is already taken.
func (s *IdempotencyStore) Reserve(ctx context.Context, rec application.IdempotencyRecord) (application.IdempotencyRecord, bool, error) {
	q := s.queries(ctx)
	row, err := q.ReserveIdempotencyKey(ctx, paymentstore.ReserveIdempotencyKeyParams{
		TenantID:       rec.TenantID,
		Operation:      rec.Operation,
		IdempotencyKey: rec.Key,
		RequestHash:    rec.RequestHash[:],
		ResourceID:     rec.ResourceID,
		CreatedAt:      rec.CreatedAt,
		ExpiresAt:      rec.ExpiresAt,
	})
	if err == nil {
		return toDomainIdempotency(row), true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return application.IdempotencyRecord{}, false, fmt.Errorf("reserve idempotency key: %w", err)
	}

	existing, err := q.GetIdempotencyKey(ctx, paymentstore.GetIdempotencyKeyParams{
		TenantID:       rec.TenantID,
		Operation:      rec.Operation,
		IdempotencyKey: rec.Key,
	})
	if err != nil {
		return application.IdempotencyRecord{}, false, fmt.Errorf("get existing idempotency key: %w", err)
	}
	return toDomainIdempotency(existing), false, nil
}

// Complete stores the response snapshot and marks the record COMPLETED.
func (s *IdempotencyStore) Complete(ctx context.Context, tenantID, operation, key string, resp application.StoredResponse) error {
	affected, err := s.queries(ctx).CompleteIdempotencyKey(ctx, paymentstore.CompleteIdempotencyKeyParams{
		TenantID:            tenantID,
		Operation:           operation,
		IdempotencyKey:      key,
		ResponseStatus:      int32(resp.Status),
		ResponseContentType: resp.ContentType,
		ResponseBody:        resp.Body,
	})
	if err != nil {
		return fmt.Errorf("complete idempotency key: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("complete idempotency key: %w", application.ErrIdempotencyRecordNotFound)
	}
	return nil
}

// Get returns the idempotency record for the given scope.
func (s *IdempotencyStore) Get(ctx context.Context, tenantID, operation, key string) (application.IdempotencyRecord, error) {
	row, err := s.queries(ctx).GetIdempotencyKey(ctx, paymentstore.GetIdempotencyKeyParams{
		TenantID:       tenantID,
		Operation:      operation,
		IdempotencyKey: key,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return application.IdempotencyRecord{}, application.ErrIdempotencyRecordNotFound
	}
	if err != nil {
		return application.IdempotencyRecord{}, fmt.Errorf("get idempotency key: %w", err)
	}
	return toDomainIdempotency(row), nil
}

// WaitForCompletion polls the record until it is COMPLETED, the deadline
// passes or the context is cancelled.
func (s *IdempotencyStore) WaitForCompletion(ctx context.Context, tenantID, operation, key string, until time.Time) (application.IdempotencyRecord, error) {
	for {
		rec, err := s.Get(ctx, tenantID, operation, key)
		if err != nil {
			return application.IdempotencyRecord{}, err
		}
		if rec.State == application.IdempotencyCompleted {
			return rec, nil
		}
		remaining := time.Until(until)
		if remaining <= 0 {
			return rec, nil
		}
		wait := idempotencyPollInterval
		if remaining < wait {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return application.IdempotencyRecord{}, ctx.Err()
		case <-timer.C:
		}
	}
}
