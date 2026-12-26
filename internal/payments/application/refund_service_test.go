package application

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

func mustMoney(t *testing.T, minor int64, currency string) domain.Money {
	t.Helper()
	m, err := domain.NewMoney(minor, currency)
	if err != nil {
		t.Fatalf("NewMoney(%d, %q) unexpected error = %v", minor, currency, err)
	}
	return m
}

func capturedHarnessPayment(t *testing.T, h *harness) domain.PaymentIntent {
	t.Helper()
	p := h.authorizedPayment(t)
	h.gateway.captureResults = append(h.gateway.captureResults, providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref_cap"})
	captured, err := h.service.CapturePayment(context.Background(), CapturePaymentCommand{TenantID: "ten_1", PaymentID: p.ID})
	if err != nil {
		t.Fatalf("CapturePayment() unexpected error = %v", err)
	}
	if captured.Status != domain.PaymentCaptured {
		t.Fatalf("captured payment status = %s, want CAPTURED", captured.Status)
	}
	return captured
}

func refundCommand(t *testing.T, paymentID, key string, minor int64) RefundPaymentCommand {
	t.Helper()
	return RefundPaymentCommand{
		TenantID:       "ten_1",
		PaymentID:      paymentID,
		IdempotencyKey: key,
		Amount:         mustMoney(t, minor, "EUR"),
		Reason:         "customer request",
	}
}

func TestRefundPaymentSuccessReplayAndLedgerEvent(t *testing.T) {
	h := newHarness(t)
	p := capturedHarnessPayment(t, h)
	h.gateway.refundResults = append(h.gateway.refundResults,
		providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref_refund_1"},
		providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref_refund_2"},
	)

	cmd := refundCommand(t, p.ID, "refund-key-1", 25000)
	refund, err := h.service.RefundPayment(context.Background(), cmd)
	if err != nil {
		t.Fatalf("RefundPayment() unexpected error = %v", err)
	}
	if refund.Status != domain.RefundSucceeded || refund.ReservedAmount.MinorUnits != 0 || refund.ProviderReference != "ref_refund_1" {
		t.Fatalf("refund = %+v", refund)
	}
	if len(h.gateway.refundCalls) != 1 {
		t.Fatalf("provider refund calls = %d, want 1", len(h.gateway.refundCalls))
	}
	call := h.gateway.refundCalls[0]
	if call.IdempotencyKey != refund.ID || call.RefundID != refund.ID || call.PaymentID != p.ID || call.Amount.MinorUnits != 25000 {
		t.Fatalf("provider refund request = %+v", call)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentPartiallyRefunded || payment.RefundedAmount.MinorUnits != 25000 || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after refund = %+v", payment)
	}
	if len(h.ledger.refundCalls) != 1 {
		t.Fatalf("ledger refund calls = %d, want 1", len(h.ledger.refundCalls))
	}
	ledgerCmd := h.ledger.refundCalls[0]
	if ledgerCmd.RefundID != refund.ID || ledgerCmd.PaymentID != p.ID || ledgerCmd.ProviderID != "stub" || ledgerCmd.MerchantID != "mer_1" {
		t.Fatalf("ledger refund command = %+v", ledgerCmd)
	}
	if ledgerCmd.Amount.MinorUnits != 25000 || ledgerCmd.CapturedAmount.MinorUnits != 100000 || ledgerCmd.CapturedFee.MinorUnits != 3000 ||
		ledgerCmd.AlreadyRefundedAmount.MinorUnits != 0 || ledgerCmd.AlreadyReversedFee.MinorUnits != 0 {
		t.Fatalf("ledger refund amounts = %+v", ledgerCmd)
	}
	if len(refundEvents(h)) != 1 || refundEvents(h)[0].Type != "payment.partially_refunded.v1" {
		t.Fatalf("events = %+v", refundEvents(h))
	}
	var payload map[string]any
	if err := json.Unmarshal(refundEvents(h)[0].Payload, &payload); err != nil {
		t.Fatalf("decode event payload: %v", err)
	}
	if payload["refund_id"] != refund.ID || payload["payment_id"] != p.ID || payload["status"] != "PARTIALLY_REFUNDED" {
		t.Fatalf("event payload = %+v", payload)
	}

	replay, err := h.service.RefundPayment(context.Background(), cmd)
	if err != nil {
		t.Fatalf("replay RefundPayment() unexpected error = %v", err)
	}
	if replay.ID != refund.ID {
		t.Fatalf("replay refund id = %s, want %s", replay.ID, refund.ID)
	}
	if len(h.gateway.refundCalls) != 1 || len(h.ledger.refundCalls) != 1 || len(refundEvents(h)) != 1 {
		t.Fatalf("replay duplicated side effects: provider=%d ledger=%d events=%d", len(h.gateway.refundCalls), len(h.ledger.refundCalls), len(refundEvents(h)))
	}

	conflict := cmd
	conflict.Amount = mustMoney(t, 26000, "EUR")
	if _, err := h.service.RefundPayment(context.Background(), conflict); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key different payload error = %v, want %v", err, ErrIdempotencyConflict)
	}

	second, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "refund-key-2", 75000))
	if err != nil {
		t.Fatalf("second RefundPayment() unexpected error = %v", err)
	}
	if second.Status != domain.RefundSucceeded {
		t.Fatalf("second refund = %+v", second)
	}
	if len(h.ledger.refundCalls) != 2 {
		t.Fatalf("ledger refund calls after second = %d, want 2", len(h.ledger.refundCalls))
	}
	secondLedger := h.ledger.refundCalls[1]
	if secondLedger.AlreadyRefundedAmount.MinorUnits != 25000 || secondLedger.AlreadyReversedFee.MinorUnits != 750 {
		t.Fatalf("second ledger context = %+v", secondLedger)
	}
	if len(refundEvents(h)) != 2 || refundEvents(h)[1].Type != "payment.refunded.v1" {
		t.Fatalf("events after full refund = %+v", refundEvents(h))
	}
	payment, err = h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() after full refund unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentRefunded || payment.RefundedAmount.MinorUnits != 100000 || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after full refund = %+v", payment)
	}

	page, err := h.service.ListRefunds(context.Background(), "ten_1", p.ID, "", 0)
	if err != nil {
		t.Fatalf("ListRefunds() unexpected error = %v", err)
	}
	if len(page.Data) != 2 || page.Data[0].ID != refund.ID || page.Data[1].ID != second.ID {
		t.Fatalf("refund page = %+v", page)
	}
	firstPage, err := h.service.ListRefunds(context.Background(), "ten_1", p.ID, "", 1)
	if err != nil {
		t.Fatalf("ListRefunds() first page unexpected error = %v", err)
	}
	if len(firstPage.Data) != 1 || firstPage.NextCursor == "" {
		t.Fatalf("first refund page = %+v", firstPage)
	}
	nextPage, err := h.service.ListRefunds(context.Background(), "ten_1", p.ID, firstPage.NextCursor, 1)
	if err != nil {
		t.Fatalf("ListRefunds() next page unexpected error = %v", err)
	}
	if len(nextPage.Data) != 1 || nextPage.Data[0].ID != second.ID {
		t.Fatalf("next refund page = %+v", nextPage)
	}
	if _, err := h.service.GetRefund(context.Background(), "ten_2", refund.ID); !errors.Is(err, ErrRefundNotFound) {
		t.Fatalf("cross-tenant GetRefund() error = %v, want %v", err, ErrRefundNotFound)
	}
}

func TestRefundPaymentDefinitiveFailureReleasesReservation(t *testing.T) {
	h := newHarness(t)
	p := capturedHarnessPayment(t, h)
	h.gateway.refundResults = append(h.gateway.refundResults,
		providers.OperationResult{Status: providers.StatusFailed, FailureClass: providers.FailureDeclined},
		providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref_ok"},
	)

	failed, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "refund-failed", 40000))
	if err != nil {
		t.Fatalf("RefundPayment() unexpected error = %v", err)
	}
	if failed.Status != domain.RefundFailed || failed.ReservedAmount.MinorUnits != 0 || failed.FailureClass != domain.FailureDeclined {
		t.Fatalf("failed refund = %+v", failed)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentCaptured || payment.RefundedAmount.MinorUnits != 0 || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after failed refund = %+v", payment)
	}
	if len(h.ledger.refundCalls) != 0 || len(refundEvents(h)) != 0 {
		t.Fatalf("failed refund produced ledger/events: %d/%d", len(h.ledger.refundCalls), len(refundEvents(h)))
	}

	// The released amount is available again for a full refund.
	full, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "refund-full", 100000))
	if err != nil {
		t.Fatalf("full RefundPayment() unexpected error = %v", err)
	}
	if full.Status != domain.RefundSucceeded {
		t.Fatalf("full refund = %+v", full)
	}
}

func TestRefundPaymentUnknownKeepsReservation(t *testing.T) {
	h := newHarness(t)
	p := capturedHarnessPayment(t, h)
	h.gateway.refundResults = append(h.gateway.refundResults,
		providers.OperationResult{Status: providers.StatusUnknown, FailureClass: providers.FailureUnknownOutcome},
		providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref_ok"},
	)

	unknown, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "refund-unknown", 40000))
	if err != nil {
		t.Fatalf("RefundPayment() unexpected error = %v", err)
	}
	if unknown.Status != domain.RefundUnknown || unknown.ReservedAmount.MinorUnits != 40000 {
		t.Fatalf("unknown refund = %+v, want UNKNOWN with 40000 reserved", unknown)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentCaptured || payment.RefundedAmount.MinorUnits != 0 || payment.RefundedReservedAmount.MinorUnits != 40000 {
		t.Fatalf("payment after UNKNOWN refund = %+v", payment)
	}
	if len(h.ledger.refundCalls) != 0 || len(refundEvents(h)) != 0 {
		t.Fatalf("UNKNOWN refund produced ledger/events: %d/%d", len(h.ledger.refundCalls), len(refundEvents(h)))
	}

	if _, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "refund-too-much", 70000)); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("refund above available error = %v, want %v", err, ErrRefundConflict)
	}
	if len(h.gateway.refundCalls) != 1 {
		t.Fatalf("provider calls after rejected refund = %d, want 1", len(h.gateway.refundCalls))
	}

	remaining, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "refund-remaining", 60000))
	if err != nil {
		t.Fatalf("remaining RefundPayment() unexpected error = %v", err)
	}
	if remaining.Status != domain.RefundSucceeded {
		t.Fatalf("remaining refund = %+v", remaining)
	}
	payment, err = h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() after remaining unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentPartiallyRefunded || payment.RefundedAmount.MinorUnits != 60000 || payment.RefundedReservedAmount.MinorUnits != 40000 {
		t.Fatalf("payment after remaining refund = %+v", payment)
	}
}

func TestRefundPaymentRejectsNonCapturedAndExcess(t *testing.T) {
	h := newHarness(t)
	p := h.createPayment(t)
	if _, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "refund-created", 100)); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("refund on CREATED error = %v, want %v", err, ErrRefundConflict)
	}
	if len(h.gateway.refundCalls) != 0 {
		t.Fatalf("provider called for non-captured refund")
	}

	captured := capturedHarnessPayment(t, h)
	if _, err := h.service.RefundPayment(context.Background(), refundCommand(t, captured.ID, "refund-excess", 100001)); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("excess refund error = %v, want %v", err, ErrRefundConflict)
	}
	if len(h.gateway.refundCalls) != 0 {
		t.Fatalf("provider called for excess refund")
	}
	if _, err := h.service.RefundPayment(context.Background(), RefundPaymentCommand{
		TenantID:       "ten_1",
		PaymentID:      captured.ID,
		IdempotencyKey: "refund-wrong-currency",
		Amount:         mustMoney(t, 100, "USD"),
	}); !errors.Is(err, domain.ErrCurrencyMismatch) {
		t.Fatalf("wrong currency refund error = %v, want %v", err, domain.ErrCurrencyMismatch)
	}
}

func refundEvents(h *harness) []Event {
	out := make([]Event, 0)
	for _, event := range h.events.events {
		if event.Type == "payment.partially_refunded.v1" || event.Type == "payment.refunded.v1" {
			out = append(out, event)
		}
	}
	return out
}
