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
	uow  *postgres.UnitOfWork
}

// NewIdempotencyStore builds the store over a pgx pool.
func NewIdempotencyStore(pool *pgxpool.Pool) *IdempotencyStore {
	return &IdempotencyStore{pool: pool, uow: postgres.NewUnitOfWork(pool)}
}

func (s *IdempotencyStore) queries(ctx context.Context) *paymentstore.Queries {
	return paymentstore.New(postgres.Querier(ctx, s.pool))
}

// Reserve inserts an IN_PROGRESS record or returns the existing one when the
// composite primary key is already taken.
func (s *IdempotencyStore) Reserve(ctx context.Context, rec application.IdempotencyRecord) (application.IdempotencyRecord, bool, error) {
	if err := postgres.RequireTenant(rec.TenantID); err != nil {
		return application.IdempotencyRecord{}, false, err
	}
	q := s.queries(ctx)
	row, err := q.ReserveIdempotencyKey(ctx, paymentstore.ReserveIdempotencyKeyParams{
		TenantID:       rec.TenantID,
		Operation:      rec.Operation,
		IdempotencyKey: rec.Key,
		RequestHash:    rec.RequestHash[:],
		ResourceID:     rec.ResourceID,
		CreatedAt:      rec.CreatedAt,
		ExpiresAt:      rec.ExpiresAt,
		OwnerID:        rec.OwnerID,
		LeaseExpiresAt: rec.LeaseExpiresAt,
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
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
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
	if err := postgres.RequireTenant(tenantID); err != nil {
		return application.IdempotencyRecord{}, err
	}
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
// passes or the context is cancelled. Each poll runs in its own short tenant
// transaction so waiting never holds a connection open.
func (s *IdempotencyStore) WaitForCompletion(ctx context.Context, tenantID, operation, key string, until time.Time) (application.IdempotencyRecord, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return application.IdempotencyRecord{}, err
	}
	for {
		var rec application.IdempotencyRecord
		err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
			var getErr error
			rec, getErr = s.Get(ctx, tenantID, operation, key)
			return getErr
		})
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

// ClaimExpired atomically leases IN_PROGRESS records whose lease expired or
// was never set, incrementing their attempts.
func (s *IdempotencyStore) ClaimExpired(ctx context.Context, now time.Time, ownerID string, leaseExpiresAt time.Time, limit int) ([]application.IdempotencyRecord, error) {
	rows, err := s.queries(ctx).ClaimExpiredIdempotencyKeys(ctx, paymentstore.ClaimExpiredIdempotencyKeysParams{
		LeaseExpiresAt:   &now,
		Limit:            int32(limit),
		OwnerID:          ownerID,
		LeaseExpiresAt_2: &leaseExpiresAt,
	})
	if err != nil {
		return nil, fmt.Errorf("claim expired idempotency keys: %w", err)
	}
	out := make([]application.IdempotencyRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainIdempotency(row))
	}
	return out, nil
}

// ClaimUnknown leases COMPLETED authorization records whose payment is UNKNOWN.
func (s *IdempotencyStore) ClaimUnknown(ctx context.Context, now time.Time, ownerID string, leaseExpiresAt time.Time, limit int) ([]application.IdempotencyRecord, error) {
	rows, err := s.queries(ctx).ClaimUnknownAuthorizationKeys(ctx, paymentstore.ClaimUnknownAuthorizationKeysParams{
		LeaseExpiresAt:   &now,
		Limit:            int32(limit),
		OwnerID:          ownerID,
		LeaseExpiresAt_2: &leaseExpiresAt,
	})
	if err != nil {
		return nil, fmt.Errorf("claim unknown authorization keys: %w", err)
	}
	out := make([]application.IdempotencyRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainIdempotency(row))
	}
	return out, nil
}

// Release renews the lease of a record only when ownerID still owns it.
func (s *IdempotencyStore) Release(ctx context.Context, tenantID, operation, key, ownerID string, leaseExpiresAt time.Time) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	_, err := s.queries(ctx).ReleaseIdempotencyKeyLease(ctx, paymentstore.ReleaseIdempotencyKeyLeaseParams{
		TenantID:       tenantID,
		Operation:      operation,
		IdempotencyKey: key,
		OwnerID:        ownerID,
		LeaseExpiresAt: &leaseExpiresAt,
	})
	if err != nil {
		return fmt.Errorf("release idempotency lease: %w", err)
	}
	return nil
}

// CountInProgress returns the number of IN_PROGRESS idempotency keys.
func (s *IdempotencyStore) CountInProgress(ctx context.Context) (int64, error) {
	count, err := s.queries(ctx).CountInProgressIdempotencyKeys(ctx)
	if err != nil {
		return 0, fmt.Errorf("count in-progress idempotency keys: %w", err)
	}
	return count, nil
}
