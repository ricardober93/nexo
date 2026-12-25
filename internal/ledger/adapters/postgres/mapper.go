package ledgerpostgres

import (
	"github.com/ricardober93/nexo/internal/ledger/adapters/postgres/ledgerstore"
	"github.com/ricardober93/nexo/internal/ledger/domain"
)

func toDomainAccount(row ledgerstore.LedgerAccount) domain.Account {
	return domain.Account{
		ID:        row.ID,
		TenantID:  row.TenantID,
		Type:      domain.AccountType(row.Type),
		ScopeRef:  row.ScopeRef,
		Currency:  row.Currency,
		CreatedAt: row.CreatedAt.UTC(),
	}
}

func toDomainEntry(row ledgerstore.LedgerJournalEntry, postings []domain.Posting) domain.JournalEntry {
	if postings == nil {
		postings = []domain.Posting{}
	}
	return domain.JournalEntry{
		ID:          row.ID,
		TenantID:    row.TenantID,
		PaymentID:   row.PaymentID,
		Currency:    row.Currency,
		SourceType:  domain.SourceType(row.SourceType),
		SourceID:    row.SourceID,
		ReversalOf:  row.ReversalOf,
		Description: row.Description,
		Postings:    postings,
		CreatedAt:   row.CreatedAt.UTC(),
	}
}

func toDomainPostings(rows []ledgerstore.LedgerPosting, currency string) []domain.Posting {
	out := make([]domain.Posting, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.Posting{
			ID:        row.ID,
			AccountID: row.AccountID,
			Direction: domain.Direction(row.Direction),
			Amount: domain.Money{
				MinorUnits: row.AmountMinor,
				Currency:   currency,
			},
		})
	}
	return out
}
