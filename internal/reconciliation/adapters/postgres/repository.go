// Package postgres implements the reconciliation repositories over PostgreSQL.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/reconciliation/adapters/postgres/reconciliationstore"
	"github.com/ricardober93/nexo/internal/reconciliation/application"
	"github.com/ricardober93/nexo/internal/reconciliation/domain"
)

// Repository persists reconciliation runs, snapshots and discrepancies.
type Repository struct {
	pool *pgxpool.Pool
}

// NewRepository builds a repository over a pgx pool.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func (r *Repository) queries(ctx context.Context) *reconciliationstore.Queries {
	return reconciliationstore.New(postgres.Querier(ctx, r.pool))
}

// CreateRun inserts a run.
func (r *Repository) CreateRun(ctx context.Context, run domain.Run) error {
	if err := postgres.RequireTenant(run.TenantID); err != nil {
		return err
	}
	err := r.queries(ctx).CreateReconciliationRun(ctx, reconciliationstore.CreateReconciliationRunParams{
		ID:               run.ID,
		TenantID:         run.TenantID,
		ProviderID:       run.ProviderID,
		PeriodStart:      run.PeriodStart.UTC(),
		PeriodEnd:        run.PeriodEnd.UTC(),
		Status:           string(run.Status),
		Checked:          int32(run.Checked),
		Matched:          int32(run.Matched),
		DiscrepancyCount: int32(run.DiscrepancyCount),
		Error:            run.Error,
		CreatedAt:        run.CreatedAt.UTC(),
		StartedAt:        run.StartedAt,
		FinishedAt:       run.FinishedAt,
	})
	if err != nil {
		return fmt.Errorf("create reconciliation run: %w", err)
	}
	return nil
}

// GetRun returns a run scoped to its tenant.
func (r *Repository) GetRun(ctx context.Context, tenantID, runID string) (domain.Run, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Run{}, err
	}
	row, err := r.queries(ctx).GetReconciliationRun(ctx, reconciliationstore.GetReconciliationRunParams{TenantID: tenantID, ID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Run{}, application.ErrRunNotFound
	}
	if err != nil {
		return domain.Run{}, fmt.Errorf("get reconciliation run: %w", err)
	}
	return toDomainRun(row), nil
}

// UpdateRun persists the counters and status of a run.
func (r *Repository) UpdateRun(ctx context.Context, run domain.Run) error {
	if err := postgres.RequireTenant(run.TenantID); err != nil {
		return err
	}
	affected, err := r.queries(ctx).UpdateReconciliationRun(ctx, reconciliationstore.UpdateReconciliationRunParams{
		TenantID:         run.TenantID,
		ID:               run.ID,
		Status:           string(run.Status),
		Checked:          int32(run.Checked),
		Matched:          int32(run.Matched),
		DiscrepancyCount: int32(run.DiscrepancyCount),
		Error:            run.Error,
		StartedAt:        run.StartedAt,
		FinishedAt:       run.FinishedAt,
	})
	if err != nil {
		return fmt.Errorf("update reconciliation run: %w", err)
	}
	if affected == 0 {
		return application.ErrRunNotFound
	}
	return nil
}

// ClaimPendingRuns atomically marks up to limit PENDING runs as RUNNING.
func (r *Repository) ClaimPendingRuns(ctx context.Context, limit int, now time.Time) ([]domain.Run, error) {
	startedAt := now.UTC()
	rows, err := r.queries(ctx).ClaimPendingReconciliationRuns(ctx, reconciliationstore.ClaimPendingReconciliationRunsParams{
		Limit:     int32(limit),
		StartedAt: &startedAt,
	})
	if err != nil {
		return nil, fmt.Errorf("claim pending reconciliation runs: %w", err)
	}
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainRun(row))
	}
	return out, nil
}

// ListRuns returns a filtered page of runs.
func (r *Repository) ListRuns(ctx context.Context, tenantID string, filter application.RunFilter, after *application.RunCursor, limit int) ([]domain.Run, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	params := reconciliationstore.ListReconciliationRunsParams{
		TenantID:   tenantID,
		ProviderID: filter.ProviderID,
		Status:     filter.Status,
		FromTs:     filter.From,
		ToTs:       filter.To,
		Limit:      int32(limit),
	}
	if after != nil {
		at := after.CreatedAt.UTC()
		params.CursorAt = &at
		params.CursorID = pgtype.Text{String: after.ID, Valid: true}
	}
	rows, err := r.queries(ctx).ListReconciliationRuns(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("list reconciliation runs: %w", err)
	}
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainRun(row))
	}
	return out, nil
}

// SaveExternalOperations replaces the provider statement snapshot of a run.
func (r *Repository) SaveExternalOperations(ctx context.Context, tenantID, runID string, ops []domain.ExternalOperation) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	q := r.queries(ctx)
	if err := q.DeleteExternalOperationsForRun(ctx, reconciliationstore.DeleteExternalOperationsForRunParams{TenantID: tenantID, RunID: runID}); err != nil {
		return fmt.Errorf("clear external operations: %w", err)
	}
	for _, op := range ops {
		if err := q.InsertExternalOperation(ctx, reconciliationstore.InsertExternalOperationParams{
			TenantID:          tenantID,
			RunID:             runID,
			ProviderID:        op.ProviderID,
			ProviderReference: op.ProviderReference,
			IdempotencyKey:    op.IdempotencyKey,
			Operation:         op.Operation,
			Status:            op.Status,
			AmountMinor:       op.AmountMinor,
			Currency:          op.Currency,
			OccurredAt:        op.OccurredAt.UTC(),
		}); err != nil {
			return fmt.Errorf("insert external operation: %w", err)
		}
	}
	return nil
}

// InsertDiscrepancies inserts classified discrepancies, ignoring open
// duplicates for the same provider, external reference and type.
func (r *Repository) InsertDiscrepancies(ctx context.Context, discrepancies []domain.Discrepancy) error {
	if len(discrepancies) == 0 {
		return nil
	}
	if err := postgres.RequireTenant(discrepancies[0].TenantID); err != nil {
		return err
	}
	q := r.queries(ctx)
	for _, d := range discrepancies {
		if _, err := q.InsertReconciliationDiscrepancy(ctx, reconciliationstore.InsertReconciliationDiscrepancyParams{
			ID:          d.ID,
			TenantID:    d.TenantID,
			RunID:       d.RunID,
			ProviderID:  d.ProviderID,
			PaymentID:   d.PaymentID,
			ExternalRef: d.ExternalRef,
			InternalRef: d.InternalRef,
			Type:        string(d.Type),
			Status:      string(d.Status),
			Resolution:  d.Resolution,
			ResolvedBy:  d.ResolvedBy,
			Reason:      d.Reason,
			CreatedAt:   d.CreatedAt.UTC(),
			ResolvedAt:  d.ResolvedAt,
		}); err != nil {
			return fmt.Errorf("insert discrepancy: %w", err)
		}
	}
	return nil
}

// ListDiscrepancies returns a filtered page of discrepancies.
func (r *Repository) ListDiscrepancies(ctx context.Context, tenantID string, filter application.DiscrepancyFilter, after *application.DiscrepancyCursor, limit int) ([]domain.Discrepancy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	params := reconciliationstore.ListReconciliationDiscrepanciesParams{
		TenantID:   tenantID,
		RunID:      filter.RunID,
		ProviderID: filter.ProviderID,
		Type:       filter.Type,
		Status:     filter.Status,
		FromTs:     filter.From,
		ToTs:       filter.To,
		Limit:      int32(limit),
	}
	if after != nil {
		at := after.CreatedAt.UTC()
		params.CursorAt = &at
		params.CursorID = pgtype.Text{String: after.ID, Valid: true}
	}
	rows, err := r.queries(ctx).ListReconciliationDiscrepancies(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("list discrepancies: %w", err)
	}
	out := make([]domain.Discrepancy, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainDiscrepancy(row))
	}
	return out, nil
}

// GetOpenDiscrepancy returns the open discrepancy for a provider, external
// reference and type.
func (r *Repository) GetOpenDiscrepancy(ctx context.Context, tenantID, providerID, externalRef, discrepancyType string) (domain.Discrepancy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Discrepancy{}, err
	}
	row, err := r.queries(ctx).GetOpenReconciliationDiscrepancy(ctx, reconciliationstore.GetOpenReconciliationDiscrepancyParams{
		TenantID:    tenantID,
		ProviderID:  providerID,
		ExternalRef: externalRef,
		Type:        discrepancyType,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Discrepancy{}, application.ErrDiscrepancyNotFound
	}
	if err != nil {
		return domain.Discrepancy{}, fmt.Errorf("get open discrepancy: %w", err)
	}
	return toDomainDiscrepancy(row), nil
}

// GetDiscrepancyForUpdate locks and returns a discrepancy inside the current
// transaction.
func (r *Repository) GetDiscrepancyForUpdate(ctx context.Context, tenantID, discrepancyID string) (domain.Discrepancy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Discrepancy{}, err
	}
	row, err := r.queries(ctx).GetReconciliationDiscrepancyForUpdate(ctx, reconciliationstore.GetReconciliationDiscrepancyForUpdateParams{
		TenantID: tenantID,
		ID:       discrepancyID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Discrepancy{}, application.ErrDiscrepancyNotFound
	}
	if err != nil {
		return domain.Discrepancy{}, fmt.Errorf("lock discrepancy: %w", err)
	}
	return toDomainDiscrepancy(row), nil
}

// UpdateDiscrepancy persists a resolution.
func (r *Repository) UpdateDiscrepancy(ctx context.Context, d domain.Discrepancy) error {
	if err := postgres.RequireTenant(d.TenantID); err != nil {
		return err
	}
	affected, err := r.queries(ctx).UpdateReconciliationDiscrepancy(ctx, reconciliationstore.UpdateReconciliationDiscrepancyParams{
		TenantID:   d.TenantID,
		ID:         d.ID,
		Status:     string(d.Status),
		Resolution: d.Resolution,
		ResolvedBy: d.ResolvedBy,
		Reason:     d.Reason,
		ResolvedAt: d.ResolvedAt,
	})
	if err != nil {
		return fmt.Errorf("update discrepancy: %w", err)
	}
	if affected == 0 {
		return application.ErrDiscrepancyNotFound
	}
	return nil
}

func toDomainRun(row reconciliationstore.ReconciliationRun) domain.Run {
	return domain.Run{
		ID:               row.ID,
		TenantID:         row.TenantID,
		ProviderID:       row.ProviderID,
		PeriodStart:      row.PeriodStart.UTC(),
		PeriodEnd:        row.PeriodEnd.UTC(),
		Status:           domain.RunStatus(row.Status),
		Checked:          int(row.Checked),
		Matched:          int(row.Matched),
		DiscrepancyCount: int(row.DiscrepancyCount),
		Error:            row.Error,
		CreatedAt:        row.CreatedAt.UTC(),
		StartedAt:        utcTimePtr(row.StartedAt),
		FinishedAt:       utcTimePtr(row.FinishedAt),
	}
}

func toDomainDiscrepancy(row reconciliationstore.ReconciliationDiscrepancy) domain.Discrepancy {
	return domain.Discrepancy{
		ID:          row.ID,
		TenantID:    row.TenantID,
		RunID:       row.RunID,
		ProviderID:  row.ProviderID,
		PaymentID:   row.PaymentID,
		ExternalRef: row.ExternalRef,
		InternalRef: row.InternalRef,
		Type:        domain.DiscrepancyType(row.Type),
		Status:      domain.DiscrepancyStatus(row.Status),
		Resolution:  row.Resolution,
		ResolvedBy:  row.ResolvedBy,
		Reason:      row.Reason,
		CreatedAt:   row.CreatedAt.UTC(),
		ResolvedAt:  utcTimePtr(row.ResolvedAt),
	}
}

func utcTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}

var (
	_ application.RunRepository               = (*Repository)(nil)
	_ application.DiscrepancyRepository       = (*Repository)(nil)
	_ application.ExternalOperationRepository = (*Repository)(nil)
)
