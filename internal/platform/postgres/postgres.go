// Package postgres provides the pgx pool, the unit of work and the querier
// helper shared by PostgreSQL adapters.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrTenantRequired is returned when a tenant-scoped operation is called
// without a tenant identifier.
var ErrTenantRequired = errors.New("tenant_id is required")

// ErrTenantMismatch is returned when a transaction already bound to one tenant
// is reused for a different tenant.
var ErrTenantMismatch = errors.New("transaction is bound to another tenant")

// DBTX is the subset of pgx used by repositories. Both *pgxpool.Pool and
// pgx.Tx satisfy it.
type DBTX interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type txState struct {
	tx       pgx.Tx
	tenantID string
}

type txKey struct{}

// RequireTenant validates that a repository operation received a tenant.
func RequireTenant(tenantID string) error {
	if tenantID == "" {
		return ErrTenantRequired
	}
	return nil
}

// NewPool creates a pgx pool and verifies connectivity.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// WaitForPool retries NewPool until it succeeds, the timeout expires or the
// context is cancelled.
func WaitForPool(ctx context.Context, databaseURL string, timeout time.Duration) (*pgxpool.Pool, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		pool, err := NewPool(ctx, databaseURL)
		if err == nil {
			return pool, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("database not ready after %s: %w", timeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// UnitOfWork runs functions inside a database transaction. Nested calls reuse
// the transaction stored in the context.
type UnitOfWork struct {
	pool *pgxpool.Pool
}

// NewUnitOfWork builds a UnitOfWork over a pool.
func NewUnitOfWork(pool *pgxpool.Pool) *UnitOfWork {
	return &UnitOfWork{pool: pool}
}

// WithinTx begins a transaction, injects it into the context and commits when
// fn returns nil. Any error rolls the transaction back.
func (u *UnitOfWork) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(txState); ok {
		return fn(ctx)
	}
	tx, err := u.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(context.WithValue(ctx, txKey{}, txState{tx: tx})); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// WithinTenantTx begins a transaction, sets app.tenant_id locally for the
// transaction (so RLS policies can enforce tenant isolation), injects the
// transaction into the context and commits when fn returns nil. Any error
// rolls the transaction back. Nested calls for the same tenant reuse the
// current transaction; a different tenant is rejected.
func (u *UnitOfWork) WithinTenantTx(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error {
	if err := RequireTenant(tenantID); err != nil {
		return err
	}
	if state, ok := ctx.Value(txKey{}).(txState); ok {
		switch state.tenantID {
		case tenantID:
			return fn(ctx)
		case "":
			if _, err := state.tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
				return fmt.Errorf("set tenant context: %w", err)
			}
			bound := txState{tx: state.tx, tenantID: tenantID}
			return fn(context.WithValue(ctx, txKey{}, bound))
		default:
			return ErrTenantMismatch
		}
	}
	tx, err := u.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
		return fmt.Errorf("set tenant context: %w", err)
	}
	state := txState{tx: tx, tenantID: tenantID}
	if err := fn(context.WithValue(ctx, txKey{}, state)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// Querier returns the transaction stored in the context or the pool.
func Querier(ctx context.Context, pool *pgxpool.Pool) DBTX {
	if state, ok := ctx.Value(txKey{}).(txState); ok {
		return state.tx
	}
	return pool
}
