// Package application implements the ledger use cases and declares the ports
// they depend on. It must not import adapters or infrastructure packages.
package application

import (
	"context"
	"time"

	"github.com/ricardober93/nexo/internal/ledger/domain"
)

// Page is a cursor-paginated result.
type Page[T any] struct {
	Data       []T
	NextCursor string
}

// EntryCursor is the keyset position for paginating journal entries.
type EntryCursor struct {
	CreatedAt time.Time
	ID        string
}

// EntryFilter narrows the journal entries returned by the repository.
type EntryFilter struct {
	AccountID string
	PaymentID string
	SourceID  string
	From      *time.Time
	To        *time.Time
}

// AccountRepository persists ledger accounts.
type AccountRepository interface {
	Ensure(ctx context.Context, account domain.Account) (domain.Account, error)
	Get(ctx context.Context, tenantID, id string) (domain.Account, error)
	Balance(ctx context.Context, tenantID, accountID string) (debits int64, credits int64, err error)
}

// EntryRepository persists immutable journal entries and their postings.
type EntryRepository interface {
	// Create inserts the entry and all its postings. It returns false without
	// error when the source reference already exists for the tenant.
	Create(ctx context.Context, entry domain.JournalEntry) (bool, error)
	GetByID(ctx context.Context, tenantID, id string) (domain.JournalEntry, error)
	GetBySource(ctx context.Context, tenantID string, sourceType domain.SourceType, sourceID string) (domain.JournalEntry, error)
	GetByPaymentSource(ctx context.Context, tenantID, paymentID string, sourceType domain.SourceType) (domain.JournalEntry, error)
	List(ctx context.Context, tenantID string, filter EntryFilter, after *EntryCursor, limit int) ([]domain.JournalEntry, error)
}

// UnitOfWork runs a function inside a tenant-scoped database transaction.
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
