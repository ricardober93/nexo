// Package application implements reconciliation use cases and declares the
// ports they depend on. It must not import adapters or infrastructure packages.
package application

import (
	"context"
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/reconciliation/domain"
)

// Port-level errors returned by repositories and services.
var (
	ErrRunNotFound         = errors.New("reconciliation run not found")
	ErrDiscrepancyNotFound = errors.New("reconciliation discrepancy not found")
	ErrDiscrepancyConflict = errors.New("reconciliation discrepancy conflict")
	ErrInvalidCursor       = errors.New("invalid cursor")
)

// Page is a cursor-paginated result.
type Page[T any] struct {
	Data       []T
	NextCursor string
}

// DiscrepancyCursor is the keyset position for paginating discrepancies.
type DiscrepancyCursor struct {
	CreatedAt time.Time
	ID        string
}

// RunCursor is the keyset position for paginating runs.
type RunCursor struct {
	CreatedAt time.Time
	ID        string
}

// RunFilter narrows the reconciliation run list.
type RunFilter struct {
	ProviderID string
	Status     string
	From       *time.Time
	To         *time.Time
}

// RunRepository persists reconciliation runs.
type RunRepository interface {
	CreateRun(ctx context.Context, run domain.Run) error
	GetRun(ctx context.Context, tenantID, runID string) (domain.Run, error)
	UpdateRun(ctx context.Context, run domain.Run) error
	ClaimPendingRuns(ctx context.Context, limit int, now time.Time) ([]domain.Run, error)
	ListRuns(ctx context.Context, tenantID string, filter RunFilter, after *RunCursor, limit int) ([]domain.Run, error)
}

// DiscrepancyRepository persists classified discrepancies.
type DiscrepancyRepository interface {
	InsertDiscrepancies(ctx context.Context, discrepancies []domain.Discrepancy) error
	ListDiscrepancies(ctx context.Context, tenantID string, filter DiscrepancyFilter, after *DiscrepancyCursor, limit int) ([]domain.Discrepancy, error)
	GetOpenDiscrepancy(ctx context.Context, tenantID, providerID, externalRef, discrepancyType string) (domain.Discrepancy, error)
	GetDiscrepancyForUpdate(ctx context.Context, tenantID, discrepancyID string) (domain.Discrepancy, error)
	UpdateDiscrepancy(ctx context.Context, discrepancy domain.Discrepancy) error
}

// ResolvePaymentCommand is the reconciliation-facing evidence command for
// payments and refunds.
type ResolvePaymentCommand struct {
	TenantID          string
	PaymentID         string
	ProviderReference string
	Operation         string
	Outcome           string
	RefundID          string
}

// PaymentResolver applies external evidence to an uncertain payment or refund.
type PaymentResolver interface {
	ResolveFromEvidence(ctx context.Context, cmd ResolvePaymentCommand) error
}

// AuditRecorder persists manual resolution audit records.
type AuditRecorder interface {
	Record(ctx context.Context, tenantID, actor, action, resourceType, resourceID, resolution, reason string) error
}

// DiscrepancyFilter narrows the discrepancy list.
type DiscrepancyFilter struct {
	RunID      string
	ProviderID string
	Type       string
	Status     string
	From       *time.Time
	To         *time.Time
}

// ExternalOperationRepository persists provider statement snapshots.
type ExternalOperationRepository interface {
	SaveExternalOperations(ctx context.Context, tenantID, runID string, ops []domain.ExternalOperation) error
}

// InternalOperationsSource exposes internal payment and refund operations to
// reconciliation through the payments application contract.
type InternalOperationsSource interface {
	ListInternalOperations(ctx context.Context, tenantID, providerID string, from, to time.Time) ([]domain.InternalOperation, error)
}

// StatementSource fetches the provider statement for a period.
type StatementSource interface {
	Statement(ctx context.Context, providerID string, from, to time.Time) ([]domain.ExternalOperation, error)
}

// UnitOfWork runs a function inside a database transaction.
type UnitOfWork interface {
	WithinTenantTx(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error
}

// Clock returns the current time.
type Clock interface {
	Now() time.Time
}

// IDGenerator creates opaque identifiers.
type IDGenerator interface {
	NewID(prefix string) string
}
