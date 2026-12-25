package domain

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Direction is the side of a posting.
type Direction string

const (
	DirectionDebit  Direction = "DEBIT"
	DirectionCredit Direction = "CREDIT"
)

// IsValid reports whether the direction is known.
func (d Direction) IsValid() bool {
	return d == DirectionDebit || d == DirectionCredit
}

// Opposite returns the opposite direction.
func (d Direction) Opposite() Direction {
	if d == DirectionDebit {
		return DirectionCredit
	}
	return DirectionDebit
}

// SourceType identifies the financial event that originated an entry.
type SourceType string

const (
	SourceCapture  SourceType = "capture"
	SourceRefund   SourceType = "refund"
	SourceReversal SourceType = "reversal"
)

// IsValid reports whether the source type is known.
func (s SourceType) IsValid() bool {
	switch s {
	case SourceCapture, SourceRefund, SourceReversal:
		return true
	default:
		return false
	}
}

// Posting is one debit or credit line of a journal entry.
type Posting struct {
	ID        string
	AccountID string
	Direction Direction
	Amount    Money
}

// JournalEntry is an immutable, balanced double-entry journal entry expressed
// in a single currency.
type JournalEntry struct {
	ID          string
	TenantID    string
	PaymentID   string
	Currency    string
	SourceType  SourceType
	SourceID    string
	ReversalOf  string
	Description string
	Postings    []Posting
	CreatedAt   time.Time
}

// NewJournalEntry validates and builds a balanced journal entry.
func NewJournalEntry(id, tenantID, sourceType, sourceID, reversalOf, description string, postings []Posting) (JournalEntry, error) {
	if id == "" || tenantID == "" || sourceID == "" {
		return JournalEntry{}, fmt.Errorf("%w: entry id, tenant and source id are required", ErrInvalidArgument)
	}
	st := SourceType(sourceType)
	if !st.IsValid() {
		return JournalEntry{}, fmt.Errorf("%w: %q", ErrInvalidSourceType, sourceType)
	}
	if len(postings) < 2 {
		return JournalEntry{}, fmt.Errorf("%w: at least two postings are required", ErrUnbalancedEntry)
	}

	currency := ""
	for i, p := range postings {
		if p.AccountID == "" {
			return JournalEntry{}, fmt.Errorf("%w: posting %d has no account", ErrInvalidArgument, i)
		}
		if !p.Direction.IsValid() {
			return JournalEntry{}, fmt.Errorf("%w: %q", ErrInvalidDirection, p.Direction)
		}
		if err := p.Amount.ValidatePositive(); err != nil {
			return JournalEntry{}, err
		}
		if i == 0 {
			currency = p.Amount.Currency
		} else if p.Amount.Currency != currency {
			return JournalEntry{}, fmt.Errorf("%w: %s and %s", ErrMixedCurrency, currency, p.Amount.Currency)
		}
	}

	entry := JournalEntry{
		ID:          id,
		TenantID:    tenantID,
		Currency:    currency,
		SourceType:  st,
		SourceID:    sourceID,
		ReversalOf:  reversalOf,
		Description: description,
		Postings:    append([]Posting(nil), postings...),
		CreatedAt:   time.Now().UTC(),
	}
	if !entry.IsBalanced() {
		return JournalEntry{}, fmt.Errorf("%w: debits and credits do not match", ErrUnbalancedEntry)
	}
	return entry, nil
}

// IsBalanced reports whether the entry has at least two positive postings in a
// single currency whose debits equal its credits.
func (e JournalEntry) IsBalanced() bool {
	if len(e.Postings) < 2 {
		return false
	}
	currency := ""
	var debits, credits int64
	for i, p := range e.Postings {
		if p.AccountID == "" || !p.Direction.IsValid() {
			return false
		}
		if err := p.Amount.ValidatePositive(); err != nil {
			return false
		}
		if i == 0 {
			currency = p.Amount.Currency
		} else if p.Amount.Currency != currency {
			return false
		}
		if p.Direction == DirectionDebit {
			if debits > math.MaxInt64-p.Amount.MinorUnits {
				return false
			}
			debits += p.Amount.MinorUnits
		} else {
			if credits > math.MaxInt64-p.Amount.MinorUnits {
				return false
			}
			credits += p.Amount.MinorUnits
		}
	}
	return debits > 0 && debits == credits
}

// Reversal builds a new entry with opposite signs that references the original.
func (e JournalEntry) Reversal(id, reason string) (JournalEntry, error) {
	if id == "" || strings.TrimSpace(reason) == "" {
		return JournalEntry{}, fmt.Errorf("%w: reversal id and reason are required", ErrInvalidArgument)
	}
	if len(e.Postings) == 0 {
		return JournalEntry{}, fmt.Errorf("%w: cannot reverse an entry without postings", ErrUnbalancedEntry)
	}
	postings := make([]Posting, 0, len(e.Postings))
	for _, p := range e.Postings {
		postings = append(postings, Posting{
			AccountID: p.AccountID,
			Direction: p.Direction.Opposite(),
			Amount:    p.Amount,
		})
	}
	reversal, err := NewJournalEntry(id, e.TenantID, string(SourceReversal), e.ID, e.ID, reason, postings)
	if err != nil {
		return JournalEntry{}, err
	}
	reversal.PaymentID = e.PaymentID
	return reversal, nil
}
