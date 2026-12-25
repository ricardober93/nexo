package application

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/ledger/domain"
)

var fixedNow = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

type seqIDs struct{ n int }

func (g *seqIDs) NewID(prefix string) string {
	g.n++
	return fmt.Sprintf("%s_%06d", prefix, g.n)
}

type fakeAccounts struct {
	byKey   map[string]domain.Account
	byID    map[string]domain.Account
	debits  map[string]int64
	credits map[string]int64
}

func newFakeAccounts() *fakeAccounts {
	return &fakeAccounts{
		byKey:   map[string]domain.Account{},
		byID:    map[string]domain.Account{},
		debits:  map[string]int64{},
		credits: map[string]int64{},
	}
}

func accountKey(a domain.Account) string {
	return a.TenantID + "|" + string(a.Type) + "|" + a.ScopeRef + "|" + a.Currency
}

func (r *fakeAccounts) Ensure(_ context.Context, account domain.Account) (domain.Account, error) {
	if existing, ok := r.byKey[accountKey(account)]; ok {
		return existing, nil
	}
	r.byKey[accountKey(account)] = account
	r.byID[account.TenantID+"/"+account.ID] = account
	return account, nil
}

func (r *fakeAccounts) Get(_ context.Context, tenantID, id string) (domain.Account, error) {
	account, ok := r.byID[tenantID+"/"+id]
	if !ok {
		return domain.Account{}, ErrAccountNotFound
	}
	return account, nil
}

func (r *fakeAccounts) Balance(_ context.Context, tenantID, accountID string) (int64, int64, error) {
	key := tenantID + "/" + accountID
	return r.debits[key], r.credits[key], nil
}

type fakeEntries struct {
	accounts *fakeAccounts
	byID     map[string]domain.JournalEntry
	bySource map[string]domain.JournalEntry
}

func newFakeEntries(accounts *fakeAccounts) *fakeEntries {
	return &fakeEntries{
		accounts: accounts,
		byID:     map[string]domain.JournalEntry{},
		bySource: map[string]domain.JournalEntry{},
	}
}

func sourceKey(tenantID string, sourceType domain.SourceType, sourceID string) string {
	return tenantID + "|" + string(sourceType) + "|" + sourceID
}

func (r *fakeEntries) Create(_ context.Context, entry domain.JournalEntry) (bool, error) {
	key := sourceKey(entry.TenantID, entry.SourceType, entry.SourceID)
	if _, ok := r.bySource[key]; ok {
		return false, nil
	}
	r.bySource[key] = entry
	r.byID[entry.TenantID+"/"+entry.ID] = entry
	for _, p := range entry.Postings {
		accountKey := entry.TenantID + "/" + p.AccountID
		if p.Direction == domain.DirectionDebit {
			r.accounts.debits[accountKey] += p.Amount.MinorUnits
		} else {
			r.accounts.credits[accountKey] += p.Amount.MinorUnits
		}
	}
	return true, nil
}

func (r *fakeEntries) GetByID(_ context.Context, tenantID, id string) (domain.JournalEntry, error) {
	entry, ok := r.byID[tenantID+"/"+id]
	if !ok {
		return domain.JournalEntry{}, ErrEntryNotFound
	}
	return entry, nil
}

func (r *fakeEntries) GetBySource(_ context.Context, tenantID string, sourceType domain.SourceType, sourceID string) (domain.JournalEntry, error) {
	entry, ok := r.bySource[sourceKey(tenantID, sourceType, sourceID)]
	if !ok {
		return domain.JournalEntry{}, ErrEntryNotFound
	}
	return entry, nil
}

func (r *fakeEntries) GetByPaymentSource(_ context.Context, tenantID, paymentID string, sourceType domain.SourceType) (domain.JournalEntry, error) {
	var found *domain.JournalEntry
	for _, entry := range r.byID {
		if entry.TenantID != tenantID || entry.PaymentID != paymentID || entry.SourceType != sourceType {
			continue
		}
		candidate := entry
		if found == nil || candidate.CreatedAt.Before(found.CreatedAt) ||
			(candidate.CreatedAt.Equal(found.CreatedAt) && candidate.ID < found.ID) {
			found = &candidate
		}
	}
	if found == nil {
		return domain.JournalEntry{}, ErrEntryNotFound
	}
	return *found, nil
}

func (r *fakeEntries) List(_ context.Context, tenantID string, filter EntryFilter, after *EntryCursor, limit int) ([]domain.JournalEntry, error) {
	var out []domain.JournalEntry
	for _, entry := range r.byID {
		if entry.TenantID != tenantID {
			continue
		}
		if filter.PaymentID != "" && entry.PaymentID != filter.PaymentID {
			continue
		}
		if filter.SourceID != "" && entry.SourceID != filter.SourceID {
			continue
		}
		if filter.From != nil && entry.CreatedAt.Before(*filter.From) {
			continue
		}
		if filter.To != nil && !entry.CreatedAt.Before(*filter.To) {
			continue
		}
		if filter.AccountID != "" {
			found := false
			for _, p := range entry.Postings {
				if p.AccountID == filter.AccountID {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if after != nil {
			if entry.CreatedAt.Before(after.CreatedAt) {
				continue
			}
			if entry.CreatedAt.Equal(after.CreatedAt) && entry.ID <= after.ID {
				continue
			}
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type fakeUnitOfWork struct{ open int }

func (u *fakeUnitOfWork) WithinTenantTx(ctx context.Context, tenantID string, fn func(context.Context) error) error {
	if tenantID == "" {
		return errors.New("tenant_id is required")
	}
	u.open++
	defer func() { u.open-- }()
	return fn(ctx)
}

type serviceHarness struct {
	service  *LedgerService
	accounts *fakeAccounts
	entries  *fakeEntries
	ids      *seqIDs
}

func newServiceHarness(t *testing.T) *serviceHarness {
	t.Helper()
	accounts := newFakeAccounts()
	entries := newFakeEntries(accounts)
	uow := &fakeUnitOfWork{}
	ids := &seqIDs{}
	svc, err := NewLedgerService(Dependencies{
		Accounts:   accounts,
		Entries:    entries,
		UnitOfWork: uow,
		Clock:      &fakeClock{now: fixedNow},
		IDs:        ids,
	})
	if err != nil {
		t.Fatalf("NewLedgerService() unexpected error = %v", err)
	}
	return &serviceHarness{service: svc, accounts: accounts, entries: entries, ids: ids}
}

func money(t *testing.T, minor int64, currency string) domain.Money {
	t.Helper()
	m, err := domain.NewMoney(minor, currency)
	if err != nil {
		t.Fatalf("NewMoney() unexpected error = %v", err)
	}
	return m
}

func captureCommand(t *testing.T) RecordCaptureCommand {
	t.Helper()
	return RecordCaptureCommand{
		TenantID:           "ten_1",
		PaymentID:          "pay_1",
		CaptureOperationID: "att_1",
		ProviderID:         "alpha-pay",
		MerchantID:         "mer_1",
		Amount:             money(t, 100000, "EUR"),
		Fee:                money(t, 3000, "EUR"),
	}
}

func TestRecordCaptureSplitsAmountAndFee(t *testing.T) {
	h := newServiceHarness(t)
	entry, err := h.service.RecordCapture(context.Background(), captureCommand(t))
	if err != nil {
		t.Fatalf("RecordCapture() unexpected error = %v", err)
	}
	if !entry.IsBalanced() {
		t.Fatal("entry is not balanced")
	}
	if entry.SourceType != domain.SourceCapture || entry.SourceID != "att_1" || entry.PaymentID != "pay_1" {
		t.Fatalf("entry metadata = %+v", entry)
	}
	if len(entry.Postings) != 3 {
		t.Fatalf("postings = %d, want 3", len(entry.Postings))
	}

	byAccount := map[string]domain.Posting{}
	for _, p := range entry.Postings {
		byAccount[p.AccountID] = p
	}
	for _, account := range h.accounts.byKey {
		p, ok := byAccount[account.ID]
		if !ok {
			t.Fatalf("no posting for account %s (%s)", account.ID, account.Type)
		}
		switch account.Type {
		case domain.AccountProviderClearing:
			if p.Direction != domain.DirectionDebit || p.Amount.MinorUnits != 100000 {
				t.Fatalf("clearing posting = %+v, want DEBIT 100000", p)
			}
		case domain.AccountMerchantPayable:
			if p.Direction != domain.DirectionCredit || p.Amount.MinorUnits != 97000 {
				t.Fatalf("merchant posting = %+v, want CREDIT 97000", p)
			}
		case domain.AccountPlatformFeeRevenue:
			if p.Direction != domain.DirectionCredit || p.Amount.MinorUnits != 3000 {
				t.Fatalf("fee posting = %+v, want CREDIT 3000", p)
			}
		default:
			t.Fatalf("unexpected account type %s", account.Type)
		}
	}

	balances := map[domain.AccountType]int64{}
	for _, account := range h.accounts.byKey {
		balance, err := h.service.AccountBalance(context.Background(), "ten_1", account.ID)
		if err != nil {
			t.Fatalf("AccountBalance() unexpected error = %v", err)
		}
		balances[account.Type] = balance.MinorUnits
	}
	if balances[domain.AccountProviderClearing] != 100000 ||
		balances[domain.AccountMerchantPayable] != 97000 ||
		balances[domain.AccountPlatformFeeRevenue] != 3000 {
		t.Fatalf("balances = %+v", balances)
	}
}

func TestPostedCaptureFeeReadsFeeFromCaptureEntry(t *testing.T) {
	h := newServiceHarness(t)
	if _, err := h.service.RecordCapture(context.Background(), captureCommand(t)); err != nil {
		t.Fatalf("RecordCapture() unexpected error = %v", err)
	}
	fee, err := h.service.PostedCaptureFee(context.Background(), "ten_1", "pay_1", "EUR")
	if err != nil {
		t.Fatalf("PostedCaptureFee() unexpected error = %v", err)
	}
	if fee.MinorUnits != 3000 || fee.Currency != "EUR" {
		t.Fatalf("PostedCaptureFee() = %+v, want 3000 EUR", fee)
	}
	if _, err := h.service.PostedCaptureFee(context.Background(), "ten_1", "pay_1", "USD"); !errors.Is(err, domain.ErrCurrencyMismatch) {
		t.Fatalf("currency mismatch error = %v, want %v", err, domain.ErrCurrencyMismatch)
	}
	if _, err := h.service.PostedCaptureFee(context.Background(), "ten_1", "pay_missing", "EUR"); !errors.Is(err, ErrEntryNotFound) {
		t.Fatalf("missing capture error = %v, want %v", err, ErrEntryNotFound)
	}
}

func TestPostedCaptureFeeZeroWhenCaptureHasNoFee(t *testing.T) {
	h := newServiceHarness(t)
	cmd := captureCommand(t)
	cmd.Fee = domain.Money{Currency: "EUR"}
	if _, err := h.service.RecordCapture(context.Background(), cmd); err != nil {
		t.Fatalf("RecordCapture() unexpected error = %v", err)
	}
	fee, err := h.service.PostedCaptureFee(context.Background(), "ten_1", "pay_1", "EUR")
	if err != nil {
		t.Fatalf("PostedCaptureFee() unexpected error = %v", err)
	}
	if fee.MinorUnits != 0 || fee.Currency != "EUR" {
		t.Fatalf("PostedCaptureFee() = %+v, want 0 EUR", fee)
	}
}

func TestRecordCaptureReplayReturnsExistingEntry(t *testing.T) {
	h := newServiceHarness(t)
	first, err := h.service.RecordCapture(context.Background(), captureCommand(t))
	if err != nil {
		t.Fatalf("first RecordCapture() unexpected error = %v", err)
	}
	second, err := h.service.RecordCapture(context.Background(), captureCommand(t))
	if err != nil {
		t.Fatalf("replay RecordCapture() unexpected error = %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("replay entry id = %s, want %s", second.ID, first.ID)
	}
	if len(h.entries.byID) != 1 || len(h.entries.bySource) != 1 {
		t.Fatalf("entries stored = %d/%d, want 1/1", len(h.entries.byID), len(h.entries.bySource))
	}
	if len(h.entries.byID["ten_1/"+first.ID].Postings) != 3 {
		t.Fatalf("postings duplicated on replay")
	}
}

func TestRecordCaptureRejectsInvalidFee(t *testing.T) {
	h := newServiceHarness(t)
	cmd := captureCommand(t)
	cmd.Fee = money(t, 100001, "EUR")
	if _, err := h.service.RecordCapture(context.Background(), cmd); !errors.Is(err, ErrFeeExceedsAmount) {
		t.Fatalf("fee exceeds amount error = %v, want %v", err, ErrFeeExceedsAmount)
	}
	cmd = captureCommand(t)
	cmd.Fee = domain.Money{MinorUnits: 3000, Currency: "USD"}
	if _, err := h.service.RecordCapture(context.Background(), cmd); !errors.Is(err, domain.ErrCurrencyMismatch) {
		t.Fatalf("fee currency mismatch error = %v, want %v", err, domain.ErrCurrencyMismatch)
	}
	if len(h.entries.byID) != 0 {
		t.Fatalf("entries stored after invalid commands = %d, want 0", len(h.entries.byID))
	}
}

func TestReverseEntryRestoresBalancesAndIsIdempotent(t *testing.T) {
	h := newServiceHarness(t)
	original, err := h.service.RecordCapture(context.Background(), captureCommand(t))
	if err != nil {
		t.Fatalf("RecordCapture() unexpected error = %v", err)
	}

	reversal, err := h.service.ReverseEntry(context.Background(), ReverseEntryCommand{
		TenantID: "ten_1",
		EntryID:  original.ID,
		Reason:   "duplicate capture",
	})
	if err != nil {
		t.Fatalf("ReverseEntry() unexpected error = %v", err)
	}
	if reversal.ReversalOf != original.ID || reversal.SourceType != domain.SourceReversal || reversal.SourceID != original.ID {
		t.Fatalf("reversal metadata = %+v", reversal)
	}
	if !reversal.IsBalanced() {
		t.Fatal("reversal is not balanced")
	}
	for _, account := range h.accounts.byKey {
		balance, err := h.service.AccountBalance(context.Background(), "ten_1", account.ID)
		if err != nil {
			t.Fatalf("AccountBalance() unexpected error = %v", err)
		}
		if balance.MinorUnits != 0 {
			t.Fatalf("balance of %s after reversal = %d, want 0", account.Type, balance.MinorUnits)
		}
	}

	again, err := h.service.ReverseEntry(context.Background(), ReverseEntryCommand{
		TenantID: "ten_1",
		EntryID:  original.ID,
		Reason:   "duplicate capture",
	})
	if err != nil {
		t.Fatalf("replay ReverseEntry() unexpected error = %v", err)
	}
	if again.ID != reversal.ID {
		t.Fatalf("replayed reversal id = %s, want %s", again.ID, reversal.ID)
	}
	if len(h.entries.byID) != 2 {
		t.Fatalf("entries stored = %d, want 2", len(h.entries.byID))
	}
}

func TestListEntriesFiltersAndPaginates(t *testing.T) {
	h := newServiceHarness(t)
	first, err := h.service.RecordCapture(context.Background(), captureCommand(t))
	if err != nil {
		t.Fatalf("first RecordCapture() unexpected error = %v", err)
	}
	h.ids.n++
	cmd := captureCommand(t)
	cmd.PaymentID = "pay_2"
	cmd.CaptureOperationID = "att_2"
	cmd.Amount = money(t, 200000, "EUR")
	cmd.Fee = money(t, 6000, "EUR")
	second, err := h.service.RecordCapture(context.Background(), cmd)
	if err != nil {
		t.Fatalf("second RecordCapture() unexpected error = %v", err)
	}

	page, err := h.service.ListEntries(context.Background(), ListEntriesQuery{TenantID: "ten_1", Limit: 1})
	if err != nil {
		t.Fatalf("ListEntries() unexpected error = %v", err)
	}
	if len(page.Data) != 1 || page.Data[0].ID != first.ID || page.NextCursor == "" {
		t.Fatalf("first page = %+v", page)
	}
	next, err := h.service.ListEntries(context.Background(), ListEntriesQuery{TenantID: "ten_1", Cursor: page.NextCursor})
	if err != nil {
		t.Fatalf("ListEntries() next page unexpected error = %v", err)
	}
	if len(next.Data) != 1 || next.Data[0].ID != second.ID || next.NextCursor != "" {
		t.Fatalf("second page = %+v", next)
	}

	filtered, err := h.service.ListEntries(context.Background(), ListEntriesQuery{TenantID: "ten_1", PaymentID: "pay_2"})
	if err != nil {
		t.Fatalf("ListEntries() filtered unexpected error = %v", err)
	}
	if len(filtered.Data) != 1 || filtered.Data[0].PaymentID != "pay_2" {
		t.Fatalf("filtered page = %+v", filtered)
	}

	other, err := h.service.ListEntries(context.Background(), ListEntriesQuery{TenantID: "ten_2"})
	if err != nil {
		t.Fatalf("ListEntries() other tenant unexpected error = %v", err)
	}
	if len(other.Data) != 0 {
		t.Fatalf("other tenant sees %d entries, want 0", len(other.Data))
	}
}

func TestListEntriesRejectsInvalidCursorAndPeriod(t *testing.T) {
	h := newServiceHarness(t)
	if _, err := h.service.ListEntries(context.Background(), ListEntriesQuery{TenantID: "ten_1", Cursor: "not-base64"}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("invalid cursor error = %v, want %v", err, ErrInvalidCursor)
	}
	from := fixedNow
	to := fixedNow.Add(-time.Hour)
	if _, err := h.service.ListEntries(context.Background(), ListEntriesQuery{TenantID: "ten_1", From: &from, To: &to}); !errors.Is(err, ErrInvalidPeriod) {
		t.Fatalf("invalid period error = %v, want %v", err, ErrInvalidPeriod)
	}
}

func TestRecordRefundCompensatingEntryAndReplay(t *testing.T) {
	h := newServiceHarness(t)
	capture, err := h.service.RecordCapture(context.Background(), captureCommand(t))
	if err != nil {
		t.Fatalf("RecordCapture() unexpected error = %v", err)
	}
	if !capture.IsBalanced() {
		t.Fatal("capture entry is not balanced")
	}

	refundCmd := RecordRefundCommand{
		TenantID:              "ten_1",
		PaymentID:             "pay_1",
		RefundID:              "ref_1",
		ProviderID:            "alpha-pay",
		MerchantID:            "mer_1",
		Amount:                money(t, 25000, "EUR"),
		CapturedAmount:        money(t, 100000, "EUR"),
		CapturedFee:           money(t, 3000, "EUR"),
		AlreadyRefundedAmount: domain.Money{Currency: "EUR"},
		AlreadyReversedFee:    domain.Money{Currency: "EUR"},
	}
	refund, err := h.service.RecordRefund(context.Background(), refundCmd)
	if err != nil {
		t.Fatalf("RecordRefund() unexpected error = %v", err)
	}
	if refund.SourceType != domain.SourceRefund || refund.SourceID != "ref_1" || refund.PaymentID != "pay_1" || !refund.IsBalanced() {
		t.Fatalf("refund entry = %+v", refund)
	}
	if len(refund.Postings) != 3 {
		t.Fatalf("refund postings = %d, want 3", len(refund.Postings))
	}
	byAccount := map[string]domain.Posting{}
	for _, p := range refund.Postings {
		byAccount[p.AccountID] = p
	}
	for _, account := range h.accounts.byKey {
		p := byAccount[account.ID]
		switch account.Type {
		case domain.AccountProviderClearing:
			if p.Direction != domain.DirectionCredit || p.Amount.MinorUnits != 25000 {
				t.Fatalf("clearing posting = %+v, want CREDIT 25000", p)
			}
		case domain.AccountMerchantPayable:
			if p.Direction != domain.DirectionDebit || p.Amount.MinorUnits != 24250 {
				t.Fatalf("merchant posting = %+v, want DEBIT 24250", p)
			}
		case domain.AccountPlatformFeeRevenue:
			if p.Direction != domain.DirectionDebit || p.Amount.MinorUnits != 750 {
				t.Fatalf("fee posting = %+v, want DEBIT 750", p)
			}
		}
	}

	replay, err := h.service.RecordRefund(context.Background(), refundCmd)
	if err != nil {
		t.Fatalf("replay RecordRefund() unexpected error = %v", err)
	}
	if replay.ID != refund.ID {
		t.Fatalf("replay refund id = %s, want %s", replay.ID, refund.ID)
	}
	if len(h.entries.byID) != 2 || len(h.entries.bySource) != 2 {
		t.Fatalf("entries stored after refund replay = %d/%d, want 2/2", len(h.entries.byID), len(h.entries.bySource))
	}

	secondCmd := RecordRefundCommand{
		TenantID:              "ten_1",
		PaymentID:             "pay_1",
		RefundID:              "ref_2",
		ProviderID:            "alpha-pay",
		MerchantID:            "mer_1",
		Amount:                money(t, 75000, "EUR"),
		CapturedAmount:        money(t, 100000, "EUR"),
		CapturedFee:           money(t, 3000, "EUR"),
		AlreadyRefundedAmount: money(t, 25000, "EUR"),
		AlreadyReversedFee:    money(t, 750, "EUR"),
	}
	second, err := h.service.RecordRefund(context.Background(), secondCmd)
	if err != nil {
		t.Fatalf("second RecordRefund() unexpected error = %v", err)
	}
	if !second.IsBalanced() || len(second.Postings) != 3 {
		t.Fatalf("second refund entry = %+v", second)
	}
	byAccount = map[string]domain.Posting{}
	for _, p := range second.Postings {
		byAccount[p.AccountID] = p
	}
	for _, account := range h.accounts.byKey {
		p := byAccount[account.ID]
		switch account.Type {
		case domain.AccountProviderClearing:
			if p.Direction != domain.DirectionCredit || p.Amount.MinorUnits != 75000 {
				t.Fatalf("clearing posting = %+v, want CREDIT 75000", p)
			}
		case domain.AccountMerchantPayable:
			if p.Direction != domain.DirectionDebit || p.Amount.MinorUnits != 72750 {
				t.Fatalf("merchant posting = %+v, want DEBIT 72750", p)
			}
		case domain.AccountPlatformFeeRevenue:
			if p.Direction != domain.DirectionDebit || p.Amount.MinorUnits != 2250 {
				t.Fatalf("fee posting = %+v, want DEBIT 2250", p)
			}
		}
	}
	for _, account := range h.accounts.byKey {
		balance, err := h.service.AccountBalance(context.Background(), "ten_1", account.ID)
		if err != nil {
			t.Fatalf("AccountBalance() unexpected error = %v", err)
		}
		if balance.MinorUnits != 0 {
			t.Fatalf("balance of %s after total refund = %d, want 0", account.Type, balance.MinorUnits)
		}
	}

	invalid := secondCmd
	invalid.RefundID = "ref_3"
	invalid.Amount = money(t, 1, "EUR")
	invalid.AlreadyRefundedAmount = money(t, 100000, "EUR")
	if _, err := h.service.RecordRefund(context.Background(), invalid); !errors.Is(err, domain.ErrInvalidAmount) {
		t.Fatalf("refund after total refund error = %v, want %v", err, domain.ErrInvalidAmount)
	}
}
