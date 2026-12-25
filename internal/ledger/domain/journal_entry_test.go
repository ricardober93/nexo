package domain

import (
	"errors"
	"testing"
	"time"
)

var fixedTime = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func posting(t *testing.T, account string, direction Direction, minor int64, currency string) Posting {
	t.Helper()
	amount, err := NewMoney(minor, currency)
	if err != nil {
		t.Fatalf("NewMoney() unexpected error = %v", err)
	}
	return Posting{AccountID: account, Direction: direction, Amount: amount}
}

func TestNewJournalEntryBalancedCapture(t *testing.T) {
	postings := []Posting{
		posting(t, "acc_clearing", DirectionDebit, 100000, "EUR"),
		posting(t, "acc_merchant", DirectionCredit, 97000, "EUR"),
		posting(t, "acc_fee", DirectionCredit, 3000, "EUR"),
	}
	entry, err := NewJournalEntry("lje_1", "ten_1", string(SourceCapture), "att_1", "", "capture pay_1", postings)
	if err != nil {
		t.Fatalf("NewJournalEntry() unexpected error = %v", err)
	}
	if !entry.IsBalanced() {
		t.Fatal("entry is not balanced")
	}
	if entry.Currency != "EUR" || entry.SourceType != SourceCapture || entry.SourceID != "att_1" {
		t.Fatalf("entry = %+v", entry)
	}
	if len(entry.Postings) != 3 {
		t.Fatalf("postings = %d, want 3", len(entry.Postings))
	}
}

func TestNewJournalEntryRejectsUnbalanced(t *testing.T) {
	postings := []Posting{
		posting(t, "acc_clearing", DirectionDebit, 100000, "EUR"),
		posting(t, "acc_merchant", DirectionCredit, 97000, "EUR"),
	}
	_, err := NewJournalEntry("lje_1", "ten_1", string(SourceCapture), "att_1", "", "capture", postings)
	if !errors.Is(err, ErrUnbalancedEntry) {
		t.Fatalf("error = %v, want %v", err, ErrUnbalancedEntry)
	}
}

func TestNewJournalEntryRejectsMixedCurrencies(t *testing.T) {
	postings := []Posting{
		posting(t, "acc_clearing", DirectionDebit, 100000, "EUR"),
		posting(t, "acc_merchant", DirectionCredit, 100000, "USD"),
	}
	_, err := NewJournalEntry("lje_1", "ten_1", string(SourceCapture), "att_1", "", "capture", postings)
	if !errors.Is(err, ErrMixedCurrency) {
		t.Fatalf("error = %v, want %v", err, ErrMixedCurrency)
	}
}

func TestNewJournalEntryRejectsNonPositivePosting(t *testing.T) {
	postings := []Posting{
		{AccountID: "acc_clearing", Direction: DirectionDebit, Amount: Money{MinorUnits: 0, Currency: "EUR"}},
		{AccountID: "acc_merchant", Direction: DirectionCredit, Amount: Money{MinorUnits: 0, Currency: "EUR"}},
	}
	_, err := NewJournalEntry("lje_1", "ten_1", string(SourceCapture), "att_1", "", "capture", postings)
	if !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("error = %v, want %v", err, ErrInvalidAmount)
	}

	postings[0].Amount.MinorUnits = -10
	postings[1].Amount.MinorUnits = -10
	_, err = NewJournalEntry("lje_1", "ten_1", string(SourceCapture), "att_1", "", "capture", postings)
	if !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("negative error = %v, want %v", err, ErrInvalidAmount)
	}
}

func TestNewJournalEntryRejectsFewerThanTwoPostings(t *testing.T) {
	_, err := NewJournalEntry("lje_1", "ten_1", string(SourceCapture), "att_1", "", "capture", []Posting{
		posting(t, "acc_clearing", DirectionDebit, 100, "EUR"),
	})
	if !errors.Is(err, ErrUnbalancedEntry) {
		t.Fatalf("error = %v, want %v", err, ErrUnbalancedEntry)
	}
}

func TestJournalEntryReversalOppositeSigns(t *testing.T) {
	entry, err := NewJournalEntry("lje_1", "ten_1", string(SourceCapture), "att_1", "", "capture", []Posting{
		posting(t, "acc_clearing", DirectionDebit, 100000, "EUR"),
		posting(t, "acc_merchant", DirectionCredit, 97000, "EUR"),
		posting(t, "acc_fee", DirectionCredit, 3000, "EUR"),
	})
	if err != nil {
		t.Fatalf("NewJournalEntry() unexpected error = %v", err)
	}
	entry.PaymentID = "pay_1"

	reversal, err := entry.Reversal("lje_2", "duplicate capture")
	if err != nil {
		t.Fatalf("Reversal() unexpected error = %v", err)
	}
	if reversal.ReversalOf != entry.ID || reversal.SourceType != SourceReversal || reversal.SourceID != entry.ID {
		t.Fatalf("reversal metadata = %+v", reversal)
	}
	if reversal.PaymentID != "pay_1" {
		t.Fatalf("reversal payment = %q, want pay_1", reversal.PaymentID)
	}
	if !reversal.IsBalanced() {
		t.Fatal("reversal is not balanced")
	}
	for i, p := range reversal.Postings {
		original := entry.Postings[i]
		if p.AccountID != original.AccountID || p.Amount != original.Amount {
			t.Fatalf("posting %d = %+v, want account/amount from %+v", i, p, original)
		}
		if p.Direction != original.Direction.Opposite() {
			t.Fatalf("posting %d direction = %s, want opposite of %s", i, p.Direction, original.Direction)
		}
	}
}

func TestNewAccountValidatesTypeAndCurrency(t *testing.T) {
	acc, err := NewAccount("acc_1", "ten_1", AccountProviderClearing, "alpha-pay", "EUR", fixedTime)
	if err != nil {
		t.Fatalf("NewAccount() unexpected error = %v", err)
	}
	if acc.Type != AccountProviderClearing || !acc.Type.IsDebitNormal() {
		t.Fatalf("account = %+v", acc)
	}
	if _, err := NewAccount("acc_1", "ten_1", "BOGUS", "scope", "EUR", fixedTime); !errors.Is(err, ErrInvalidAccountType) {
		t.Fatalf("invalid type error = %v, want %v", err, ErrInvalidAccountType)
	}
	if _, err := NewAccount("acc_1", "ten_1", AccountMerchantPayable, "mer_1", "XXX", fixedTime); !errors.Is(err, ErrUnsupportedCurrency) {
		t.Fatalf("invalid currency error = %v, want %v", err, ErrUnsupportedCurrency)
	}
}
