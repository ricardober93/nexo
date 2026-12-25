// Package ledgerpostgres implements the ledger repositories declared by the
// application layer over PostgreSQL.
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

// AccountRepository persists ledger accounts.
type AccountRepository struct {
	pool *pgxpool.Pool
}

// NewAccountRepository builds a repository over a pgx pool.
func NewAccountRepository(pool *pgxpool.Pool) *AccountRepository {
	return &AccountRepository{pool: pool}
}

func (r *AccountRepository) queries(ctx context.Context) *ledgerstore.Queries {
	return ledgerstore.New(postgres.Querier(ctx, r.pool))
}

// Ensure inserts the account if its natural key is new and returns the stored
// account (existing one on conflict).
func (r *AccountRepository) Ensure(ctx context.Context, account domain.Account) (domain.Account, error) {
	if err := postgres.RequireTenant(account.TenantID); err != nil {
		return domain.Account{}, err
	}
	q := r.queries(ctx)
	if _, err := q.InsertLedgerAccount(ctx, ledgerstore.InsertLedgerAccountParams{
		ID:        account.ID,
		TenantID:  account.TenantID,
		Type:      string(account.Type),
		ScopeRef:  account.ScopeRef,
		Currency:  account.Currency,
		CreatedAt: account.CreatedAt,
	}); err != nil {
		return domain.Account{}, fmt.Errorf("ensure ledger account: %w", err)
	}
	row, err := q.GetLedgerAccountByKey(ctx, ledgerstore.GetLedgerAccountByKeyParams{
		TenantID: account.TenantID,
		Type:     string(account.Type),
		ScopeRef: account.ScopeRef,
		Currency: account.Currency,
	})
	if err != nil {
		return domain.Account{}, fmt.Errorf("get ledger account by key: %w", err)
	}
	return toDomainAccount(row), nil
}

// Get returns an account scoped to its tenant.
func (r *AccountRepository) Get(ctx context.Context, tenantID, id string) (domain.Account, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Account{}, err
	}
	row, err := r.queries(ctx).GetLedgerAccount(ctx, ledgerstore.GetLedgerAccountParams{TenantID: tenantID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Account{}, application.ErrAccountNotFound
	}
	if err != nil {
		return domain.Account{}, fmt.Errorf("get ledger account: %w", err)
	}
	return toDomainAccount(row), nil
}

// Balance returns the total debits and credits of an account.
func (r *AccountRepository) Balance(ctx context.Context, tenantID, accountID string) (int64, int64, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return 0, 0, err
	}
	row, err := r.queries(ctx).SumLedgerPostingsByAccount(ctx, ledgerstore.SumLedgerPostingsByAccountParams{
		TenantID:  tenantID,
		AccountID: accountID,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("sum ledger postings: %w", err)
	}
	return row.Debits, row.Credits, nil
}
