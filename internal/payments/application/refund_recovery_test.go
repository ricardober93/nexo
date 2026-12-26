package application

import (
	"context"
	"errors"
	"testing"

	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

func processingRefundHarness(t *testing.T, minor int64, key string) (*harness, domain.PaymentIntent, domain.Refund) {
	t.Helper()
	h := newHarness(t)
	p := capturedHarnessPayment(t, h)
	amount := mustMoney(t, minor, "EUR")
	now := h.clock.Now()
	if _, err := h.payments.ReserveRefund(context.Background(), "ten_1", p.ID, amount, now); err != nil {
		t.Fatalf("ReserveRefund() unexpected error = %v", err)
	}
	refund, err := domain.NewRefund("ref_processing_"+key, "ten_1", p.ID, "stub", amount, "stuck processing", now)
	if err != nil {
		t.Fatalf("NewRefund() unexpected error = %v", err)
	}
	if err := refund.BeginProcessing(now); err != nil {
		t.Fatalf("BeginProcessing() unexpected error = %v", err)
	}
	if err := h.refunds.Create(context.Background(), refund); err != nil {
		t.Fatalf("Create refund unexpected error = %v", err)
	}
	return h, p, refund
}

func unknownRefundHarness(t *testing.T, minor int64, key string) (*harness, domain.PaymentIntent, domain.Refund) {
	t.Helper()
	h := newHarness(t)
	p := capturedHarnessPayment(t, h)
	h.gateway.refundResults = append(h.gateway.refundResults, providers.OperationResult{
		Status:       providers.StatusUnknown,
		FailureClass: providers.FailureUnknownOutcome,
	})
	refund, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, key, minor))
	if err != nil {
		t.Fatalf("RefundPayment() unexpected error = %v", err)
	}
	if refund.Status != domain.RefundUnknown {
		t.Fatalf("refund status = %s, want UNKNOWN", refund.Status)
	}
	return h, p, refund
}

func TestResolveRefundFromEvidenceSettlesIdempotently(t *testing.T) {
	h, p, refund := unknownRefundHarness(t, 40000, "resolve-settled")
	cmd := ResolveRefundCommand{
		TenantID:          "ten_1",
		RefundID:          refund.ID,
		ProviderReference: "provider_ref_evidence",
		Outcome:           "SETTLED",
	}
	if err := h.service.ResolveRefundFromEvidence(context.Background(), cmd); err != nil {
		t.Fatalf("ResolveRefundFromEvidence() unexpected error = %v", err)
	}
	resolved, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if resolved.Status != domain.RefundSucceeded || resolved.ReservedAmount.MinorUnits != 0 || resolved.ProviderReference != "provider_ref_evidence" {
		t.Fatalf("resolved refund = %+v", resolved)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentPartiallyRefunded || payment.RefundedAmount.MinorUnits != 40000 || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after evidence settlement = %+v", payment)
	}
	if len(h.ledger.refundCalls) != 1 || len(refundEvents(h)) != 1 {
		t.Fatalf("side effects = ledger:%d events:%d, want 1/1", len(h.ledger.refundCalls), len(refundEvents(h)))
	}
	if h.ledger.refundCalls[0].RefundID != refund.ID || refundEvents(h)[0].Type != "payment.partially_refunded.v1" {
		t.Fatalf("ledger/event = %+v / %+v", h.ledger.refundCalls[0], refundEvents(h)[0])
	}

	// Same evidence twice is a no-op: no duplicate ledger entry or event.
	if err := h.service.ResolveRefundFromEvidence(context.Background(), cmd); err != nil {
		t.Fatalf("replay ResolveRefundFromEvidence() unexpected error = %v", err)
	}
	if len(h.ledger.refundCalls) != 1 || len(refundEvents(h)) != 1 {
		t.Fatalf("replay duplicated side effects: ledger:%d events:%d", len(h.ledger.refundCalls), len(refundEvents(h)))
	}
	if err := h.service.ResolveRefundFromEvidence(context.Background(), ResolveRefundCommand{
		TenantID: "ten_1", RefundID: refund.ID, Outcome: "FAILED",
	}); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("conflicting evidence error = %v, want %v", err, ErrRefundConflict)
	}
}

func TestResolveRefundFromEvidenceReleasesReservation(t *testing.T) {
	h, p, refund := unknownRefundHarness(t, 40000, "resolve-failed")
	if err := h.service.ResolveRefundFromEvidence(context.Background(), ResolveRefundCommand{
		TenantID: "ten_1", RefundID: refund.ID, Outcome: "FAILED",
	}); err != nil {
		t.Fatalf("ResolveRefundFromEvidence() unexpected error = %v", err)
	}
	resolved, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if resolved.Status != domain.RefundFailed || resolved.ReservedAmount.MinorUnits != 0 {
		t.Fatalf("resolved refund = %+v, want FAILED without reservation", resolved)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentCaptured || payment.RefundedReservedAmount.MinorUnits != 0 || payment.RefundedAmount.MinorUnits != 0 {
		t.Fatalf("payment after failed evidence = %+v", payment)
	}
	if len(h.ledger.refundCalls) != 0 || len(refundEvents(h)) != 0 {
		t.Fatalf("failed evidence produced ledger/events: %d/%d", len(h.ledger.refundCalls), len(refundEvents(h)))
	}

	// The released amount is available for a new refund.
	h.gateway.refundResults = append(h.gateway.refundResults, providers.OperationResult{Status: providers.StatusSucceeded, ProviderReference: "ref_new"})
	if _, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "resolve-failed-retry", 100000)); err != nil {
		t.Fatalf("RefundPayment() after release unexpected error = %v", err)
	}
}

func TestResolveFromEvidenceContract(t *testing.T) {
	h, p, refund := unknownRefundHarness(t, 25000, "resolve-contract")
	if err := h.service.ResolveFromEvidence(context.Background(), ResolvePaymentCommand{
		TenantID:          "ten_1",
		PaymentID:         p.ID,
		ProviderReference: "provider_ref_contract",
		Operation:         "REFUND",
		Outcome:           "REFUND_SETTLED",
		RefundID:          refund.ID,
	}); err != nil {
		t.Fatalf("ResolveFromEvidence() unexpected error = %v", err)
	}
	resolved, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if resolved.Status != domain.RefundSucceeded || resolved.ProviderReference != "provider_ref_contract" {
		t.Fatalf("resolved refund = %+v", resolved)
	}
	if err := h.service.ResolveFromEvidence(context.Background(), ResolvePaymentCommand{
		TenantID: "ten_1", PaymentID: p.ID, Outcome: "UNSUPPORTED",
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("unsupported outcome error = %v, want %v", err, domain.ErrInvalidArgument)
	}
}

func TestResolveRefundFromEvidenceResolvesProcessingRefund(t *testing.T) {
	h, p, refund := processingRefundHarness(t, 40000, "evidence-processing")
	if err := h.service.ResolveRefundFromEvidence(context.Background(), ResolveRefundCommand{
		TenantID:          "ten_1",
		RefundID:          refund.ID,
		ProviderReference: "provider_ref_processing",
		Outcome:           "SETTLED",
	}); err != nil {
		t.Fatalf("ResolveRefundFromEvidence() unexpected error = %v", err)
	}
	resolved, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if resolved.Status != domain.RefundSucceeded || resolved.ReservedAmount.MinorUnits != 0 || resolved.ProviderReference != "provider_ref_processing" {
		t.Fatalf("resolved refund = %+v", resolved)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentPartiallyRefunded || payment.RefundedAmount.MinorUnits != 40000 || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after processing evidence = %+v", payment)
	}
	if len(h.ledger.refundCalls) != 1 || len(refundEvents(h)) != 1 {
		t.Fatalf("side effects = ledger:%d events:%d, want 1/1", len(h.ledger.refundCalls), len(refundEvents(h)))
	}
}

func TestRecoveryResolveOpenRefundsProcessingFromProviderStatus(t *testing.T) {
	h, p, refund := processingRefundHarness(t, 40000, "recovery-processing-settled")
	h.gateway.statusResults = []providers.OperationResult{{
		Status:            providers.StatusSucceeded,
		ProviderReference: "provider_ref_processing_recovered",
	}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveOpenRefunds(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveOpenRefunds() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 1 || report.StillUnknown != 0 {
		t.Fatalf("report = %+v, want Scanned=1 Completed=1", report)
	}
	resolved, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if resolved.Status != domain.RefundSucceeded || resolved.ProviderReference != "provider_ref_processing_recovered" {
		t.Fatalf("resolved refund = %+v", resolved)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentPartiallyRefunded || payment.RefundedAmount.MinorUnits != 40000 || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after recovery = %+v", payment)
	}
}

func TestRecoveryResolveOpenRefundsProcessingRetriesWhenProviderNotFound(t *testing.T) {
	h, p, refund := processingRefundHarness(t, 40000, "recovery-processing-not-found")
	h.gateway.statusResults = []providers.OperationResult{{Status: providers.StatusNotFound}}
	h.gateway.refundResults = []providers.OperationResult{{
		Status:            providers.StatusSucceeded,
		ProviderReference: "provider_ref_retried",
	}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveOpenRefunds(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveOpenRefunds() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 1 || report.StillUnknown != 0 {
		t.Fatalf("report = %+v, want Scanned=1 Completed=1", report)
	}
	if len(h.gateway.refundCalls) != 1 || h.gateway.refundCalls[0].IdempotencyKey != refund.ID || h.gateway.refundCalls[0].RefundID != refund.ID {
		t.Fatalf("retried refund calls = %+v, want stable key %s", h.gateway.refundCalls, refund.ID)
	}
	resolved, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if resolved.Status != domain.RefundSucceeded || resolved.ProviderReference != "provider_ref_retried" {
		t.Fatalf("resolved refund = %+v", resolved)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentPartiallyRefunded || payment.RefundedAmount.MinorUnits != 40000 || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after retry recovery = %+v", payment)
	}
}

func TestRecoveryResolveOpenRefundsProcessingKeepsReservationWhenRetryUnknown(t *testing.T) {
	h, _, refund := processingRefundHarness(t, 40000, "recovery-processing-retry-unknown")
	h.gateway.statusResults = []providers.OperationResult{{Status: providers.StatusNotFound}}
	h.gateway.refundResults = []providers.OperationResult{{
		Status:       providers.StatusUnknown,
		FailureClass: providers.FailureUnknownOutcome,
	}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveOpenRefunds(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveOpenRefunds() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 0 || report.StillUnknown != 1 {
		t.Fatalf("report = %+v, want Scanned=1 StillUnknown=1", report)
	}
	still, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if still.Status != domain.RefundProcessing || still.ReservedAmount.MinorUnits != 40000 {
		t.Fatalf("refund = %+v, want PROCESSING with reservation", still)
	}
}

func TestRefundUsesPostedCaptureFeeAfterFeeConfigChange(t *testing.T) {
	h := newHarness(t)
	p := capturedHarnessPayment(t, h)
	// Simulate a fee configuration change after capture.
	h.fees.bps = 500
	h.fees.fixedMinor = 100
	h.gateway.refundResults = []providers.OperationResult{{
		Status:            providers.StatusSucceeded,
		ProviderReference: "ref_refund_fee_change",
	}}
	refund, err := h.service.RefundPayment(context.Background(), refundCommand(t, p.ID, "fee-change-full", 100000))
	if err != nil {
		t.Fatalf("RefundPayment() unexpected error = %v", err)
	}
	if refund.Status != domain.RefundSucceeded {
		t.Fatalf("refund = %+v", refund)
	}
	if len(h.ledger.refundCalls) != 1 {
		t.Fatalf("ledger refund calls = %d, want 1", len(h.ledger.refundCalls))
	}
	cmd := h.ledger.refundCalls[0]
	if cmd.CapturedFee.MinorUnits != 3000 || cmd.AlreadyReversedFee.MinorUnits != 0 {
		t.Fatalf("ledger fee context = %+v, want posted capture fee 3000", cmd)
	}
}

func TestRecoveryResolveOpenRefundsFromProviderStatus(t *testing.T) {
	h, p, refund := unknownRefundHarness(t, 40000, "recovery-settled")
	h.gateway.statusResults = []providers.OperationResult{{
		Status:            providers.StatusSucceeded,
		ProviderReference: "provider_ref_recovered",
	}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveOpenRefunds(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveOpenRefunds() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 1 || report.StillUnknown != 0 {
		t.Fatalf("report = %+v, want Scanned=1 Completed=1", report)
	}
	if len(h.gateway.statusCalls) != 1 || h.gateway.statusCalls[0].IdempotencyKey != refund.ID {
		t.Fatalf("status calls = %+v, want refund id %s", h.gateway.statusCalls, refund.ID)
	}
	resolved, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if resolved.Status != domain.RefundSucceeded || resolved.ProviderReference != "provider_ref_recovered" {
		t.Fatalf("resolved refund = %+v", resolved)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentPartiallyRefunded || payment.RefundedAmount.MinorUnits != 40000 || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after recovery = %+v", payment)
	}
	if len(h.ledger.refundCalls) != 1 || len(refundEvents(h)) != 1 {
		t.Fatalf("side effects = ledger:%d events:%d, want 1/1", len(h.ledger.refundCalls), len(refundEvents(h)))
	}
}

func TestRecoveryResolveOpenRefundsReleasesUnknownWhenNotFound(t *testing.T) {
	h, p, refund := unknownRefundHarness(t, 40000, "recovery-not-found")
	h.gateway.statusResults = []providers.OperationResult{{Status: providers.StatusNotFound}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveOpenRefunds(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveOpenRefunds() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 1 || report.StillUnknown != 0 {
		t.Fatalf("report = %+v, want Scanned=1 Completed=1", report)
	}
	resolved, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if resolved.Status != domain.RefundFailed || resolved.ReservedAmount.MinorUnits != 0 {
		t.Fatalf("resolved refund = %+v, want FAILED without reservation", resolved)
	}
	payment, err := h.service.GetPayment(context.Background(), "ten_1", p.ID)
	if err != nil {
		t.Fatalf("GetPayment() unexpected error = %v", err)
	}
	if payment.Status != domain.PaymentCaptured || payment.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("payment after NOT_FOUND recovery = %+v", payment)
	}
	if len(h.ledger.refundCalls) != 0 || len(refundEvents(h)) != 0 {
		t.Fatalf("NOT_FOUND recovery produced ledger/events: %d/%d", len(h.ledger.refundCalls), len(refundEvents(h)))
	}
}

func TestRecoveryResolveOpenRefundsKeepsUnknownWhenStatusUnknown(t *testing.T) {
	h, _, refund := unknownRefundHarness(t, 40000, "recovery-still-unknown")
	h.gateway.statusResults = []providers.OperationResult{{
		Status:       providers.StatusUnknown,
		FailureClass: providers.FailureUnknownOutcome,
	}}
	recovery := newRecovery(t, h, nil)
	report, err := recovery.ResolveOpenRefunds(context.Background(), 10)
	if err != nil {
		t.Fatalf("ResolveOpenRefunds() unexpected error = %v", err)
	}
	if report.Scanned != 1 || report.Completed != 0 || report.StillUnknown != 1 {
		t.Fatalf("report = %+v, want Scanned=1 StillUnknown=1", report)
	}
	still, err := h.service.GetRefund(context.Background(), "ten_1", refund.ID)
	if err != nil {
		t.Fatalf("GetRefund() unexpected error = %v", err)
	}
	if still.Status != domain.RefundUnknown || still.ReservedAmount.MinorUnits != 40000 {
		t.Fatalf("refund = %+v, want UNKNOWN with reservation", still)
	}
}
