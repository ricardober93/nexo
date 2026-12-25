// Package ledgerhttp contains the HTTP adapter for the ledger module.
package ledgerhttp

import (
	"time"

	"github.com/ricardober93/nexo/internal/ledger/application"
	"github.com/ricardober93/nexo/internal/ledger/domain"
)

type moneyDTO struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type postingResponse struct {
	AccountID string   `json:"account_id"`
	Direction string   `json:"direction"`
	Amount    moneyDTO `json:"amount"`
}

type entryResponse struct {
	ID          string            `json:"id"`
	PaymentID   string            `json:"payment_id"`
	Currency    string            `json:"currency"`
	SourceType  string            `json:"source_type"`
	SourceID    string            `json:"source_id"`
	ReversalOf  string            `json:"reversal_of"`
	Description string            `json:"description"`
	Postings    []postingResponse `json:"postings"`
	CreatedAt   time.Time         `json:"created_at"`
}

type entriesPageResponse struct {
	Data       []entryResponse `json:"data"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

func toEntryResponse(entry domain.JournalEntry) entryResponse {
	postings := make([]postingResponse, 0, len(entry.Postings))
	for _, p := range entry.Postings {
		postings = append(postings, postingResponse{
			AccountID: p.AccountID,
			Direction: string(p.Direction),
			Amount: moneyDTO{
				MinorUnits: p.Amount.MinorUnits,
				Currency:   p.Amount.Currency,
			},
		})
	}
	return entryResponse{
		ID:          entry.ID,
		PaymentID:   entry.PaymentID,
		Currency:    entry.Currency,
		SourceType:  string(entry.SourceType),
		SourceID:    entry.SourceID,
		ReversalOf:  entry.ReversalOf,
		Description: entry.Description,
		Postings:    postings,
		CreatedAt:   entry.CreatedAt.UTC(),
	}
}

func toEntriesPageResponse(page application.Page[domain.JournalEntry]) entriesPageResponse {
	data := make([]entryResponse, 0, len(page.Data))
	for _, entry := range page.Data {
		data = append(data, toEntryResponse(entry))
	}
	return entriesPageResponse{Data: data, NextCursor: page.NextCursor}
}
