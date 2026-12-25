package application

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ricardober93/nexo/internal/ledger/domain"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
	feeRevenueScope  = "platform"
)

// Dependencies groups the collaborators of LedgerService.
type Dependencies struct {
	Accounts   AccountRepository
	Entries    EntryRepository
	UnitOfWork UnitOfWork
	Clock      Clock
	IDs        IDGenerator
}

// LedgerService implements the double-entry ledger use cases.
type LedgerService struct {
	accounts AccountRepository
	entries  EntryRepository
	uow      UnitOfWork
	clock    Clock
	ids      IDGenerator
}

// NewLedgerService validates dependencies and builds the service.
func NewLedgerService(deps Dependencies) (*LedgerService, error) {
	if deps.Accounts == nil || deps.Entries == nil || deps.UnitOfWork == nil ||
		deps.Clock == nil || deps.IDs == nil {
		return nil, errors.New("ledger service: missing dependency")
	}
	return &LedgerService{
		accounts: deps.Accounts,
		entries:  deps.Entries,
		uow:      deps.UnitOfWork,
		clock:    deps.Clock,
		ids:      deps.IDs,
	}, nil
}

// RecordCaptureCommand records a confirmed capture with its platform fee.
type RecordCaptureCommand struct {
	TenantID           string
	PaymentID          string
	CaptureOperationID string
	ProviderID         string
	MerchantID         string
	Amount             domain.Money
	Fee                domain.Money
}

// RecordCapture records the balanced journal entry of a confirmed capture:
// debit provider clearing for the captured amount, credit merchant payable for
// the net amount and credit platform fee revenue for the fee. Replaying the
// same capture operation returns the existing entry without duplicating
// postings.
func (s *LedgerService) RecordCapture(ctx context.Context, cmd RecordCaptureCommand) (domain.JournalEntry, error) {
	if cmd.TenantID == "" || cmd.PaymentID == "" || cmd.CaptureOperationID == "" ||
		cmd.ProviderID == "" || cmd.MerchantID == "" {
		return domain.JournalEntry{}, fmt.Errorf("%w: tenant, payment, capture operation, provider and merchant are required", domain.ErrInvalidArgument)
	}
	amount, err := domain.NewMoney(cmd.Amount.MinorUnits, cmd.Amount.Currency)
	if err != nil {
		return domain.JournalEntry{}, err
	}
	if err := cmd.Fee.ValidateNonNegative(); err != nil {
		return domain.JournalEntry{}, err
	}
	if cmd.Fee.Currency != amount.Currency {
		return domain.JournalEntry{}, fmt.Errorf("%w: fee %s does not match capture %s", domain.ErrCurrencyMismatch, cmd.Fee.Currency, amount.Currency)
	}
	if cmd.Fee.MinorUnits > amount.MinorUnits {
		return domain.JournalEntry{}, fmt.Errorf("%w: fee %d exceeds captured amount %d", ErrFeeExceedsAmount, cmd.Fee.MinorUnits, amount.MinorUnits)
	}

	var result domain.JournalEntry
	err = s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		existing, err := s.entries.GetBySource(ctx, cmd.TenantID, domain.SourceCapture, cmd.CaptureOperationID)
		if err == nil {
			result = existing
			return nil
		}
		if !errors.Is(err, ErrEntryNotFound) {
			return err
		}

		now := s.clock.Now().UTC()
		clearing, err := s.ensureAccount(ctx, cmd.TenantID, domain.AccountProviderClearing, cmd.ProviderID, amount.Currency, now)
		if err != nil {
			return err
		}
		merchant, err := s.ensureAccount(ctx, cmd.TenantID, domain.AccountMerchantPayable, cmd.MerchantID, amount.Currency, now)
		if err != nil {
			return err
		}
		net, err := amount.Sub(cmd.Fee)
		if err != nil {
			return err
		}
		postings := []domain.Posting{{
			ID:        s.ids.NewID("lpo"),
			AccountID: clearing.ID,
			Direction: domain.DirectionDebit,
			Amount:    amount,
		}}
		if net.MinorUnits > 0 {
			postings = append(postings, domain.Posting{
				ID:        s.ids.NewID("lpo"),
				AccountID: merchant.ID,
				Direction: domain.DirectionCredit,
				Amount:    net,
			})
		}
		if cmd.Fee.MinorUnits > 0 {
			feeAccount, err := s.ensureAccount(ctx, cmd.TenantID, domain.AccountPlatformFeeRevenue, feeRevenueScope, amount.Currency, now)
			if err != nil {
				return err
			}
			postings = append(postings, domain.Posting{
				ID:        s.ids.NewID("lpo"),
				AccountID: feeAccount.ID,
				Direction: domain.DirectionCredit,
				Amount:    cmd.Fee,
			})
		}

		entry, err := domain.NewJournalEntry(
			s.ids.NewID("lje"),
			cmd.TenantID,
			string(domain.SourceCapture),
			cmd.CaptureOperationID,
			"",
			"capture "+cmd.PaymentID,
			postings,
		)
		if err != nil {
			return err
		}
		entry.PaymentID = cmd.PaymentID
		entry.CreatedAt = now

		inserted, err := s.entries.Create(ctx, entry)
		if err != nil {
			return err
		}
		if inserted {
			result = entry
			return nil
		}
		existing, err = s.entries.GetBySource(ctx, cmd.TenantID, domain.SourceCapture, cmd.CaptureOperationID)
		if err != nil {
			return err
		}
		result = existing
		return nil
	})
	if err != nil {
		return domain.JournalEntry{}, err
	}
	return result, nil
}

// PostedCaptureFee returns the platform fee actually posted in the capture
// journal entry of a payment. Refunds use this immutable posted fee instead of
// recomputing it from the current fee configuration.
func (s *LedgerService) PostedCaptureFee(ctx context.Context, tenantID, paymentID, currency string) (domain.Money, error) {
	if tenantID == "" || paymentID == "" {
		return domain.Money{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	var fee domain.Money
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		entry, err := s.entries.GetByPaymentSource(ctx, tenantID, paymentID, domain.SourceCapture)
		if err != nil {
			return err
		}
		if currency != "" && entry.Currency != currency {
			return fmt.Errorf("%w: capture %s does not match %s", domain.ErrCurrencyMismatch, entry.Currency, currency)
		}
		zero, err := domain.ZeroMoney(entry.Currency)
		if err != nil {
			return err
		}
		fee = zero
		for _, posting := range entry.Postings {
			account, err := s.accounts.Get(ctx, tenantID, posting.AccountID)
			if err != nil {
				return err
			}
			if account.Type == domain.AccountPlatformFeeRevenue && posting.Direction == domain.DirectionCredit {
				fee, err = fee.Add(posting.Amount)
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return domain.Money{}, err
	}
	return fee, nil
}

// RecordRefundCommand records a settled refund with the captured fee context
// needed to reverse the fee proportionally.
type RecordRefundCommand struct {
	TenantID              string
	PaymentID             string
	RefundID              string
	ProviderID            string
	MerchantID            string
	Amount                domain.Money
	CapturedAmount        domain.Money
	CapturedFee           domain.Money
	AlreadyRefundedAmount domain.Money
	AlreadyReversedFee    domain.Money
}

// RecordRefund records the compensating entry of a settled refund: debit
// merchant payable for the net refund, debit platform fee revenue for the
// proportional fee reversal and credit provider clearing for the refunded
// amount. Replaying the same refund id returns the existing entry without
// duplicating postings.
func (s *LedgerService) RecordRefund(ctx context.Context, cmd RecordRefundCommand) (domain.JournalEntry, error) {
	if cmd.TenantID == "" || cmd.PaymentID == "" || cmd.RefundID == "" ||
		cmd.ProviderID == "" || cmd.MerchantID == "" {
		return domain.JournalEntry{}, fmt.Errorf("%w: tenant, payment, refund, provider and merchant are required", domain.ErrInvalidArgument)
	}
	if err := cmd.Amount.ValidatePositive(); err != nil {
		return domain.JournalEntry{}, err
	}

	var result domain.JournalEntry
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		existing, err := s.entries.GetBySource(ctx, cmd.TenantID, domain.SourceRefund, cmd.RefundID)
		if err == nil {
			result = existing
			return nil
		}
		if !errors.Is(err, ErrEntryNotFound) {
			return err
		}

		feeReversal, err := RefundFeeReversal(cmd.CapturedFee, cmd.CapturedAmount, cmd.AlreadyRefundedAmount, cmd.AlreadyReversedFee, cmd.Amount)
		if err != nil {
			return err
		}
		net, err := cmd.Amount.Sub(feeReversal)
		if err != nil {
			return err
		}

		now := s.clock.Now().UTC()
		clearing, err := s.ensureAccount(ctx, cmd.TenantID, domain.AccountProviderClearing, cmd.ProviderID, cmd.Amount.Currency, now)
		if err != nil {
			return err
		}
		postings := make([]domain.Posting, 0, 3)
		if net.MinorUnits > 0 {
			merchant, err := s.ensureAccount(ctx, cmd.TenantID, domain.AccountMerchantPayable, cmd.MerchantID, cmd.Amount.Currency, now)
			if err != nil {
				return err
			}
			postings = append(postings, domain.Posting{
				ID:        s.ids.NewID("lpo"),
				AccountID: merchant.ID,
				Direction: domain.DirectionDebit,
				Amount:    net,
			})
		}
		if feeReversal.MinorUnits > 0 {
			feeAccount, err := s.ensureAccount(ctx, cmd.TenantID, domain.AccountPlatformFeeRevenue, feeRevenueScope, cmd.Amount.Currency, now)
			if err != nil {
				return err
			}
			postings = append(postings, domain.Posting{
				ID:        s.ids.NewID("lpo"),
				AccountID: feeAccount.ID,
				Direction: domain.DirectionDebit,
				Amount:    feeReversal,
			})
		}
		postings = append(postings, domain.Posting{
			ID:        s.ids.NewID("lpo"),
			AccountID: clearing.ID,
			Direction: domain.DirectionCredit,
			Amount:    cmd.Amount,
		})

		entry, err := domain.NewJournalEntry(
			s.ids.NewID("lje"),
			cmd.TenantID,
			string(domain.SourceRefund),
			cmd.RefundID,
			"",
			"refund "+cmd.PaymentID,
			postings,
		)
		if err != nil {
			return err
		}
		entry.PaymentID = cmd.PaymentID
		entry.CreatedAt = now

		inserted, err := s.entries.Create(ctx, entry)
		if err != nil {
			return err
		}
		if inserted {
			result = entry
			return nil
		}
		existing, err = s.entries.GetBySource(ctx, cmd.TenantID, domain.SourceRefund, cmd.RefundID)
		if err != nil {
			return err
		}
		result = existing
		return nil
	})
	if err != nil {
		return domain.JournalEntry{}, err
	}
	return result, nil
}

// ReverseEntryCommand records a reversal entry that references an original one.
type ReverseEntryCommand struct {
	TenantID string
	EntryID  string
	Reason   string
}

// ReverseEntry creates an immutable entry with opposite signs that references
// the original. Reversing an already reversed entry returns the existing
// reversal.
func (s *LedgerService) ReverseEntry(ctx context.Context, cmd ReverseEntryCommand) (domain.JournalEntry, error) {
	if cmd.TenantID == "" || cmd.EntryID == "" || strings.TrimSpace(cmd.Reason) == "" {
		return domain.JournalEntry{}, fmt.Errorf("%w: tenant, entry and reason are required", domain.ErrInvalidArgument)
	}

	var result domain.JournalEntry
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		original, err := s.entries.GetByID(ctx, cmd.TenantID, cmd.EntryID)
		if err != nil {
			return err
		}
		existing, err := s.entries.GetBySource(ctx, cmd.TenantID, domain.SourceReversal, original.ID)
		if err == nil {
			result = existing
			return nil
		}
		if !errors.Is(err, ErrEntryNotFound) {
			return err
		}

		reversal, err := original.Reversal(s.ids.NewID("lje"), cmd.Reason)
		if err != nil {
			return err
		}
		for i := range reversal.Postings {
			reversal.Postings[i].ID = s.ids.NewID("lpo")
		}
		reversal.CreatedAt = s.clock.Now().UTC()

		inserted, err := s.entries.Create(ctx, reversal)
		if err != nil {
			return err
		}
		if inserted {
			result = reversal
			return nil
		}
		existing, err = s.entries.GetBySource(ctx, cmd.TenantID, domain.SourceReversal, original.ID)
		if err != nil {
			return err
		}
		result = existing
		return nil
	})
	if err != nil {
		return domain.JournalEntry{}, err
	}
	return result, nil
}

// ListEntriesQuery lists journal entries with filters and cursor pagination.
type ListEntriesQuery struct {
	TenantID  string
	AccountID string
	PaymentID string
	SourceID  string
	From      *time.Time
	To        *time.Time
	Cursor    string
	Limit     int
}

// ListEntries returns a chronological page of journal entries with their
// postings, scoped to the tenant.
func (s *LedgerService) ListEntries(ctx context.Context, q ListEntriesQuery) (Page[domain.JournalEntry], error) {
	if q.TenantID == "" {
		return Page[domain.JournalEntry]{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	if q.From != nil && q.To != nil && q.From.After(*q.To) {
		return Page[domain.JournalEntry]{}, fmt.Errorf("%w: from must not be after to", ErrInvalidPeriod)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}

	var after *EntryCursor
	if q.Cursor != "" {
		cursor, err := decodeEntryCursor(q.Cursor)
		if err != nil {
			return Page[domain.JournalEntry]{}, err
		}
		after = &cursor
	}

	filter := EntryFilter{
		AccountID: q.AccountID,
		PaymentID: q.PaymentID,
		SourceID:  q.SourceID,
		From:      q.From,
		To:        q.To,
	}
	var entries []domain.JournalEntry
	err := s.uow.WithinTenantTx(ctx, q.TenantID, func(ctx context.Context) error {
		var listErr error
		entries, listErr = s.entries.List(ctx, q.TenantID, filter, after, limit+1)
		return listErr
	})
	if err != nil {
		return Page[domain.JournalEntry]{}, err
	}

	page := Page[domain.JournalEntry]{Data: entries}
	if len(entries) > limit {
		page.Data = entries[:limit]
		last := page.Data[len(page.Data)-1]
		page.NextCursor = encodeEntryCursor(EntryCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	if page.Data == nil {
		page.Data = []domain.JournalEntry{}
	}
	return page, nil
}

// AccountBalance returns the balance of an account on its normal side: debits
// minus credits for provider clearing, credits minus debits for merchant
// payable and platform fee revenue.
func (s *LedgerService) AccountBalance(ctx context.Context, tenantID, accountID string) (domain.Money, error) {
	if tenantID == "" || accountID == "" {
		return domain.Money{}, fmt.Errorf("%w: tenant and account are required", domain.ErrInvalidArgument)
	}
	var balance domain.Money
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		account, err := s.accounts.Get(ctx, tenantID, accountID)
		if err != nil {
			return err
		}
		debits, credits, err := s.accounts.Balance(ctx, tenantID, accountID)
		if err != nil {
			return err
		}
		var normal int64
		if account.Type.IsDebitNormal() {
			normal = debits - credits
		} else {
			normal = credits - debits
		}
		balance = domain.Money{MinorUnits: normal, Currency: account.Currency}
		return nil
	})
	if err != nil {
		return domain.Money{}, err
	}
	return balance, nil
}

func (s *LedgerService) ensureAccount(ctx context.Context, tenantID string, accountType domain.AccountType, scopeRef, currency string, now time.Time) (domain.Account, error) {
	account, err := domain.NewAccount(s.ids.NewID("lac"), tenantID, accountType, scopeRef, currency, now)
	if err != nil {
		return domain.Account{}, err
	}
	return s.accounts.Ensure(ctx, account)
}

func encodeEntryCursor(c EntryCursor) string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeEntryCursor(raw string) (EntryCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return EntryCursor{}, ErrInvalidCursor
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return EntryCursor{}, ErrInvalidCursor
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return EntryCursor{}, ErrInvalidCursor
	}
	return EntryCursor{CreatedAt: ts.UTC(), ID: parts[1]}, nil
}
