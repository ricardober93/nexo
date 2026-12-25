package simulator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store persists simulator operations and faults.
type Store interface {
	Ping(ctx context.Context) error
	GetOperation(ctx context.Context, providerID, idempotencyKey string) (OperationRecord, error)
	CreateOperation(ctx context.Context, rec OperationRecord) (bool, error)
	ConsumeFault(ctx context.Context, providerID string, operation Operation) (Fault, bool, error)
	UpsertFault(ctx context.Context, fault Fault) error
	DeleteFault(ctx context.Context, providerID string, operation Operation) error
	Statement(ctx context.Context, providerID string, from, to time.Time) ([]StatementLine, error)
}

// PostgresStore implements Store over PostgreSQL's simulator schema.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore builds a store over a pgx pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// Ping checks database connectivity.
func (s *PostgresStore) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// GetOperation returns the operation stored for a provider and idempotency key.
func (s *PostgresStore) GetOperation(ctx context.Context, providerID, idempotencyKey string) (OperationRecord, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT provider_id, idempotency_key, operation, request_hash, amount_minor, currency,
		       status, provider_reference, failure_class, payment_id, refund_id, created_at, updated_at
		FROM simulator.simulator_operations
		WHERE provider_id = $1 AND idempotency_key = $2`,
		providerID, idempotencyKey)
	rec, err := scanOperation(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return OperationRecord{}, ErrOperationNotFound
	}
	if err != nil {
		return OperationRecord{}, fmt.Errorf("get simulator operation: %w", err)
	}
	return rec, nil
}

// CreateOperation inserts an operation if the key is free. It returns false
// when another request already stored the same provider and key.
func (s *PostgresStore) CreateOperation(ctx context.Context, rec OperationRecord) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO simulator.simulator_operations (
			provider_id, idempotency_key, operation, request_hash, amount_minor, currency,
			status, provider_reference, failure_class, payment_id, refund_id, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13
		)
		ON CONFLICT (provider_id, idempotency_key) DO NOTHING`,
		rec.ProviderID,
		rec.IdempotencyKey,
		string(rec.Operation),
		rec.RequestHash[:],
		rec.Amount.MinorUnits,
		rec.Amount.Currency,
		rec.Status,
		rec.ProviderReference,
		rec.FailureClass,
		rec.PaymentID,
		rec.RefundID,
		rec.CreatedAt,
		rec.UpdatedAt,
	)
	if err != nil {
		return false, fmt.Errorf("create simulator operation: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ConsumeFault locks the active fault for an operation, consumes one use when
// remaining is positive, and returns it. Remaining 0 means unlimited.
func (s *PostgresStore) ConsumeFault(ctx context.Context, providerID string, operation Operation) (Fault, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Fault{}, false, fmt.Errorf("begin fault transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		fault    Fault
		mode     string
		opString string
	)
	err = tx.QueryRow(ctx, `
		SELECT provider_id, operation, mode, remaining, latency_ms
		FROM simulator.simulator_faults
		WHERE provider_id = $1 AND operation = $2
		FOR UPDATE`, providerID, string(operation)).
		Scan(&fault.ProviderID, &opString, &mode, &fault.Remaining, &fault.LatencyMS)
	if errors.Is(err, pgx.ErrNoRows) {
		return Fault{}, false, nil
	}
	if err != nil {
		return Fault{}, false, fmt.Errorf("lock simulator fault: %w", err)
	}
	fault.Operation = Operation(opString)
	fault.Mode = FaultMode(mode)

	if fault.Remaining > 0 {
		if fault.Remaining == 1 {
			if _, err := tx.Exec(ctx, `
				DELETE FROM simulator.simulator_faults
				WHERE provider_id = $1 AND operation = $2`, providerID, string(operation)); err != nil {
				return Fault{}, false, fmt.Errorf("delete consumed fault: %w", err)
			}
		} else {
			if _, err := tx.Exec(ctx, `
				UPDATE simulator.simulator_faults
				SET remaining = remaining - 1
				WHERE provider_id = $1 AND operation = $2`, providerID, string(operation)); err != nil {
				return Fault{}, false, fmt.Errorf("decrement fault: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Fault{}, false, fmt.Errorf("commit fault transaction: %w", err)
	}
	return fault, true, nil
}

// UpsertFault creates or replaces the fault of a provider operation.
func (s *PostgresStore) UpsertFault(ctx context.Context, fault Fault) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO simulator.simulator_faults (provider_id, operation, mode, remaining, latency_ms)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (provider_id, operation) DO UPDATE
		SET mode = EXCLUDED.mode,
		    remaining = EXCLUDED.remaining,
		    latency_ms = EXCLUDED.latency_ms`,
		fault.ProviderID,
		string(fault.Operation),
		string(fault.Mode),
		fault.Remaining,
		fault.LatencyMS,
	)
	if err != nil {
		return fmt.Errorf("upsert simulator fault: %w", err)
	}
	return nil
}

// DeleteFault removes the fault of a provider operation.
func (s *PostgresStore) DeleteFault(ctx context.Context, providerID string, operation Operation) error {
	if _, err := s.pool.Exec(ctx, `
		DELETE FROM simulator.simulator_faults
		WHERE provider_id = $1 AND operation = $2`, providerID, string(operation)); err != nil {
		return fmt.Errorf("delete simulator fault: %w", err)
	}
	return nil
}

// Statement returns processed operations in the inclusive [from, to] period.
func (s *PostgresStore) Statement(ctx context.Context, providerID string, from, to time.Time) ([]StatementLine, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT provider_reference, idempotency_key, operation, status, amount_minor, currency, created_at
		FROM simulator.simulator_operations
		WHERE provider_id = $1 AND created_at >= $2 AND created_at <= $3
		ORDER BY created_at ASC, idempotency_key ASC`,
		providerID, from, to)
	if err != nil {
		return nil, fmt.Errorf("query simulator statement: %w", err)
	}
	defer rows.Close()

	lines := make([]StatementLine, 0)
	for rows.Next() {
		var (
			line      StatementLine
			operation string
			currency  string
		)
		if err := rows.Scan(
			&line.ProviderReference,
			&line.IdempotencyKey,
			&operation,
			&line.Status,
			&line.AmountMinor,
			&currency,
			&line.OccurredAt,
		); err != nil {
			return nil, fmt.Errorf("scan simulator statement: %w", err)
		}
		line.Operation = Operation(operation)
		line.Currency = currency
		line.OccurredAt = line.OccurredAt.UTC()
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate simulator statement: %w", err)
	}
	return lines, nil
}

func scanOperation(row pgx.Row) (OperationRecord, error) {
	var (
		rec       OperationRecord
		operation string
		hash      []byte
		currency  string
	)
	if err := row.Scan(
		&rec.ProviderID,
		&rec.IdempotencyKey,
		&operation,
		&hash,
		&rec.Amount.MinorUnits,
		&currency,
		&rec.Status,
		&rec.ProviderReference,
		&rec.FailureClass,
		&rec.PaymentID,
		&rec.RefundID,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	); err != nil {
		return OperationRecord{}, err
	}
	copy(rec.RequestHash[:], hash)
	rec.Operation = Operation(operation)
	rec.Amount.Currency = currency
	rec.CreatedAt = rec.CreatedAt.UTC()
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	return rec, nil
}

var _ Store = (*PostgresStore)(nil)
