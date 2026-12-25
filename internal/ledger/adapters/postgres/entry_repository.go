package ledgerpostgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/ledger/adapters/postgres/ledgerstore"
	"github.com/ricardober93/nexo/internal/ledger/application"
	"github.com/ricardober93/nexo/internal/ledger/domain"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// EntryRepository persists journal entries and postings.
type EntryRepository struct {
	pool *pgxpool.Pool
}

// NewEntryRepository builds a repository over a pgx pool.
func NewEntryRepository(pool *pgxpool.Pool) *EntryRepository {
	return &EntryRepository{pool: pool}
}

func (r *EntryRepository) queries(ctx context.Context) *ledgerstore.Queries {
	return ledgerstore.New(postgres.Querier(ctx, r.pool))
}

// Create inserts the entry and its postings. When the source reference is
// already registered it returns false without inserting anything.
func (r *EntryRepository) Create(ctx context.Context, entry domain.JournalEntry) (bool, error) {
	if err := postgres.RequireTenant(entry.TenantID); err != nil {
		return false, err
	}
	q := r.queries(ctx)
	inserted, err := q.InsertJournalEntry(ctx, ledgerstore.InsertJournalEntryParams{
		ID:          entry.ID,
		TenantID:    entry.TenantID,
		Currency:    entry.Currency,
		SourceType:  string(entry.SourceType),
		SourceID:    entry.SourceID,
		PaymentID:   entry.PaymentID,
		ReversalOf:  entry.ReversalOf,
		Description: entry.Description,
		CreatedAt:   entry.CreatedAt,
	})
	if err != nil {
		return false, fmt.Errorf("insert journal entry: %w", err)
	}
	if inserted == 0 {
		return false, nil
	}
	for _, p := range entry.Postings {
		if err := q.InsertLedgerPosting(ctx, ledgerstore.InsertLedgerPostingParams{
			ID:          p.ID,
			TenantID:    entry.TenantID,
			EntryID:     entry.ID,
			AccountID:   p.AccountID,
			Direction:   string(p.Direction),
			AmountMinor: p.Amount.MinorUnits,
		}); err != nil {
			return false, fmt.Errorf("insert ledger posting: %w", err)
		}
	}
	return true, nil
}

// GetByID returns an entry with its postings scoped to the tenant.
func (r *EntryRepository) GetByID(ctx context.Context, tenantID, id string) (domain.JournalEntry, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.JournalEntry{}, err
	}
	q := r.queries(ctx)
	row, err := q.GetJournalEntry(ctx, ledgerstore.GetJournalEntryParams{TenantID: tenantID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.JournalEntry{}, application.ErrEntryNotFound
	}
	if err != nil {
		return domain.JournalEntry{}, fmt.Errorf("get journal entry: %w", err)
	}
	postings, err := q.ListLedgerPostingsByEntry(ctx, ledgerstore.ListLedgerPostingsByEntryParams{TenantID: tenantID, EntryID: id})
	if err != nil {
		return domain.JournalEntry{}, fmt.Errorf("list journal postings: %w", err)
	}
	return toDomainEntry(row, toDomainPostings(postings, row.Currency)), nil
}

// GetBySource returns the entry registered for a source reference.
func (r *EntryRepository) GetBySource(ctx context.Context, tenantID string, sourceType domain.SourceType, sourceID string) (domain.JournalEntry, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.JournalEntry{}, err
	}
	q := r.queries(ctx)
	row, err := q.GetJournalEntryBySource(ctx, ledgerstore.GetJournalEntryBySourceParams{
		TenantID:   tenantID,
		SourceType: string(sourceType),
		SourceID:   sourceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.JournalEntry{}, application.ErrEntryNotFound
	}
	if err != nil {
		return domain.JournalEntry{}, fmt.Errorf("get journal entry by source: %w", err)
	}
	postings, err := q.ListLedgerPostingsByEntry(ctx, ledgerstore.ListLedgerPostingsByEntryParams{TenantID: tenantID, EntryID: row.ID})
	if err != nil {
		return domain.JournalEntry{}, fmt.Errorf("list journal postings: %w", err)
	}
	return toDomainEntry(row, toDomainPostings(postings, row.Currency)), nil
}

// GetByPaymentSource returns the first entry of a source type registered for a
// payment.
func (r *EntryRepository) GetByPaymentSource(ctx context.Context, tenantID, paymentID string, sourceType domain.SourceType) (domain.JournalEntry, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.JournalEntry{}, err
	}
	q := r.queries(ctx)
	row, err := q.GetJournalEntryByPaymentSource(ctx, ledgerstore.GetJournalEntryByPaymentSourceParams{
		TenantID:   tenantID,
		PaymentID:  paymentID,
		SourceType: string(sourceType),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.JournalEntry{}, application.ErrEntryNotFound
	}
	if err != nil {
		return domain.JournalEntry{}, fmt.Errorf("get journal entry by payment source: %w", err)
	}
	postings, err := q.ListLedgerPostingsByEntry(ctx, ledgerstore.ListLedgerPostingsByEntryParams{TenantID: tenantID, EntryID: row.ID})
	if err != nil {
		return domain.JournalEntry{}, fmt.Errorf("list journal postings: %w", err)
	}
	return toDomainEntry(row, toDomainPostings(postings, row.Currency)), nil
}

// List returns entries in chronological order with their postings.
func (r *EntryRepository) List(ctx context.Context, tenantID string, filter application.EntryFilter, after *application.EntryCursor, limit int) ([]domain.JournalEntry, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	q := r.queries(ctx)
	var (
		rows []ledgerstore.LedgerJournalEntry
		err  error
	)
	if after != nil {
		rows, err = q.ListJournalEntriesAfter(ctx, ledgerstore.ListJournalEntriesAfterParams{
			TenantID:  tenantID,
			PaymentID: filter.PaymentID,
			SourceID:  filter.SourceID,
			FromTs:    filter.From,
			ToTs:      filter.To,
			AccountID: filter.AccountID,
			CursorAt:  after.CreatedAt,
			CursorID:  after.ID,
			Limit:     int32(limit),
		})
	} else {
		rows, err = q.ListJournalEntries(ctx, ledgerstore.ListJournalEntriesParams{
			TenantID:  tenantID,
			PaymentID: filter.PaymentID,
			SourceID:  filter.SourceID,
			FromTs:    filter.From,
			ToTs:      filter.To,
			AccountID: filter.AccountID,
			Limit:     int32(limit),
		})
	}
	if err != nil {
		return nil, fmt.Errorf("list journal entries: %w", err)
	}
	if len(rows) == 0 {
		return []domain.JournalEntry{}, nil
	}

	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	postingRows, err := q.ListLedgerPostingsByEntryIDs(ctx, ledgerstore.ListLedgerPostingsByEntryIDsParams{
		TenantID: tenantID,
		EntryIds: ids,
	})
	if err != nil {
		return nil, fmt.Errorf("list journal postings: %w", err)
	}
	grouped := make(map[string][]ledgerstore.LedgerPosting, len(rows))
	for _, p := range postingRows {
		grouped[p.EntryID] = append(grouped[p.EntryID], p)
	}

	out := make([]domain.JournalEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainEntry(row, toDomainPostings(grouped[row.ID], row.Currency)))
	}
	return out, nil
}
