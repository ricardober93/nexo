package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
)

type fakeTimelineReader struct {
	ledger     []TimelineLedgerEntry
	deliveries []TimelineWebhookDelivery
	decision   *TimelineRoutingDecision
}

func (f *fakeTimelineReader) ListLedgerEntries(_ context.Context, _, _ string) ([]TimelineLedgerEntry, error) {
	return f.ledger, nil
}

func (f *fakeTimelineReader) ListWebhookDeliveries(_ context.Context, _, _ string) ([]TimelineWebhookDelivery, error) {
	return f.deliveries, nil
}

func (f *fakeTimelineReader) LatestRoutingDecision(_ context.Context, _, _ string) (*TimelineRoutingDecision, error) {
	return f.decision, nil
}

func TestListPaymentsFiltersAndPaginates(t *testing.T) {
	h := newHarness(t)
	first := h.createPayment(t)
	h.clock.now = fixedNow.Add(time.Minute)
	second := h.createPayment(t)
	h.clock.now = fixedNow.Add(2 * time.Minute)
	third := h.createPayment(t)

	page, err := h.service.ListPayments(context.Background(), ListPaymentsQuery{TenantID: "ten_1", Limit: 2})
	if err != nil {
		t.Fatalf("ListPayments() unexpected error = %v", err)
	}
	if len(page.Data) != 2 || page.NextCursor == "" {
		t.Fatalf("first page = %+v, want 2 items and next_cursor", page)
	}
	if page.Data[0].ID != third.ID || page.Data[1].ID != second.ID {
		t.Fatalf("first page order = %s, %s; want %s, %s", page.Data[0].ID, page.Data[1].ID, third.ID, second.ID)
	}

	next, err := h.service.ListPayments(context.Background(), ListPaymentsQuery{
		TenantID: "ten_1", Cursor: page.NextCursor, Limit: 2,
	})
	if err != nil {
		t.Fatalf("ListPayments(next) unexpected error = %v", err)
	}
	if len(next.Data) != 1 || next.Data[0].ID != first.ID || next.NextCursor != "" {
		t.Fatalf("next page = %+v, want only %s", next, first.ID)
	}

	filtered, err := h.service.ListPayments(context.Background(), ListPaymentsQuery{
		TenantID: "ten_1", Status: string(domain.PaymentCreated), MerchantID: "mer_1",
		CreatedFrom: &fixedNow, CreatedTo: ptrTime(fixedNow.Add(3 * time.Minute)),
	})
	if err != nil {
		t.Fatalf("ListPayments(filtered) unexpected error = %v", err)
	}
	if len(filtered.Data) != 3 {
		t.Fatalf("filtered count = %d, want 3", len(filtered.Data))
	}

	isolated, err := h.service.ListPayments(context.Background(), ListPaymentsQuery{TenantID: "ten_2"})
	if err != nil {
		t.Fatalf("ListPayments(other tenant) unexpected error = %v", err)
	}
	if len(isolated.Data) != 0 {
		t.Fatalf("other tenant saw %d payments, want 0", len(isolated.Data))
	}

	if _, err := h.service.ListPayments(context.Background(), ListPaymentsQuery{TenantID: "ten_1", Status: "BOGUS"}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("ListPayments(invalid status) error = %v, want ErrInvalidArgument", err)
	}
	if _, err := h.service.ListPayments(context.Background(), ListPaymentsQuery{TenantID: "ten_1", Cursor: "bad"}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("ListPayments(invalid cursor) error = %v, want ErrInvalidCursor", err)
	}
}

func TestGetPaymentTimelineAggregatesEvidence(t *testing.T) {
	h := newHarness(t)
	payment := h.createPayment(t)
	reader := &fakeTimelineReader{
		ledger: []TimelineLedgerEntry{{
			ID: "lje_1", PaymentID: payment.ID, Currency: "EUR",
			SourceType: "capture", SourceID: "pop_1", Description: "capture",
			Postings: []TimelineLedgerPosting{
				{AccountID: "lac_provider", Direction: "DEBIT", MinorUnits: 100000, Currency: "EUR"},
				{AccountID: "lac_merchant", Direction: "CREDIT", MinorUnits: 100000, Currency: "EUR"},
			},
			CreatedAt: fixedNow,
		}},
		deliveries: []TimelineWebhookDelivery{{
			ID: "whd_1", EndpointID: "whe_1", EventID: "evt_1", EventType: "payment.captured.v1",
			Status: "PENDING", Attempts: 0, NextAttemptAt: fixedNow, CreatedAt: fixedNow,
		}},
		decision: &TimelineRoutingDecision{
			Operation: "AUTHORIZE", ProviderID: "stub", PolicyID: "rpol_1", PolicyVersion: 1,
			Ranked: []string{"stub"}, Explanation: "selected stub",
		},
	}
	h.service.timeline = reader

	timeline, err := h.service.GetPaymentTimeline(context.Background(), "ten_1", payment.ID)
	if err != nil {
		t.Fatalf("GetPaymentTimeline() unexpected error = %v", err)
	}
	if len(timeline.Transitions) != 1 || timeline.Transitions[0].Reason != "payment_created" {
		t.Fatalf("transitions = %+v, want payment_created", timeline.Transitions)
	}
	if len(timeline.LedgerEntries) != 1 || len(timeline.WebhookDeliveries) != 1 {
		t.Fatalf("ledger/webhooks = %d/%d, want 1/1", len(timeline.LedgerEntries), len(timeline.WebhookDeliveries))
	}
	if timeline.RoutingDecision == nil || timeline.RoutingDecision.ProviderID != "stub" {
		t.Fatalf("routing decision = %+v, want stub", timeline.RoutingDecision)
	}

	if _, err := h.service.GetPaymentTimeline(context.Background(), "ten_2", payment.ID); !errors.Is(err, ErrPaymentNotFound) {
		t.Fatalf("cross-tenant timeline error = %v, want ErrPaymentNotFound", err)
	}
}

func TestGetPaymentTimelineRequiresReader(t *testing.T) {
	h := newHarness(t)
	payment := h.createPayment(t)
	if _, err := h.service.GetPaymentTimeline(context.Background(), "ten_1", payment.ID); err == nil {
		t.Fatal("GetPaymentTimeline() without reader error = nil, want error")
	}
}

func ptrTime(value time.Time) *time.Time {
	return &value
}
