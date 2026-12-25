package domain

import (
	"errors"
	"testing"
	"time"
)

func TestReserveSettleRefundStatusAndAmounts(t *testing.T) {
	p := capturedTestPayment(t)
	if err := p.ReserveRefund("ref_1", mustMoney(t, 25000, "EUR"), testNow.Add(time.Second)); err != nil {
		t.Fatalf("ReserveRefund() unexpected error = %v", err)
	}
	if p.Status != PaymentCaptured || p.RefundedAmount.MinorUnits != 0 || p.RefundedReservedAmount.MinorUnits != 25000 {
		t.Fatalf("after reserve status/refunded/reserved = %s/%d/%d", p.Status, p.RefundedAmount.MinorUnits, p.RefundedReservedAmount.MinorUnits)
	}
	if p.Version != 6 {
		t.Fatalf("version after reserve = %d, want 6", p.Version)
	}

	if err := p.SettleRefund("ref_1", mustMoney(t, 25000, "EUR"), testNow.Add(2*time.Second)); err != nil {
		t.Fatalf("SettleRefund() unexpected error = %v", err)
	}
	if p.Status != PaymentPartiallyRefunded || p.RefundedAmount.MinorUnits != 25000 || p.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("after settle status/refunded/reserved = %s/%d/%d", p.Status, p.RefundedAmount.MinorUnits, p.RefundedReservedAmount.MinorUnits)
	}

	if err := p.ReserveRefund("ref_2", mustMoney(t, 75000, "EUR"), testNow.Add(3*time.Second)); err != nil {
		t.Fatalf("second ReserveRefund() unexpected error = %v", err)
	}
	if p.Status != PaymentPartiallyRefunded || p.RefundedReservedAmount.MinorUnits != 75000 {
		t.Fatalf("status changed on reserve: %s reserved=%d", p.Status, p.RefundedReservedAmount.MinorUnits)
	}
	if err := p.SettleRefund("ref_2", mustMoney(t, 75000, "EUR"), testNow.Add(4*time.Second)); err != nil {
		t.Fatalf("second SettleRefund() unexpected error = %v", err)
	}
	if p.Status != PaymentRefunded || p.RefundedAmount.MinorUnits != 100000 || p.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("after total settle status/refunded/reserved = %s/%d/%d", p.Status, p.RefundedAmount.MinorUnits, p.RefundedReservedAmount.MinorUnits)
	}
}

func TestReserveRefundRejectsExcessAndInvalidState(t *testing.T) {
	p := capturedTestPayment(t)
	if err := p.ReserveRefund("ref_1", mustMoney(t, 60000, "EUR"), testNow); err != nil {
		t.Fatalf("first ReserveRefund() unexpected error = %v", err)
	}
	version := p.Version
	err := p.ReserveRefund("ref_2", mustMoney(t, 50000, "EUR"), testNow)
	if !errors.Is(err, ErrInsufficientAmount) {
		t.Fatalf("excess refund error = %v, want %v", err, ErrInsufficientAmount)
	}
	if p.RefundedReservedAmount.MinorUnits != 60000 || p.Version != version {
		t.Fatalf("payment changed after rejected reservation: reserved=%d version=%d", p.RefundedReservedAmount.MinorUnits, p.Version)
	}

	created := newTestPayment(t)
	if err := created.ReserveRefund("ref_1", mustMoney(t, 100, "EUR"), testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("reserve on non-captured error = %v, want %v", err, ErrInvalidTransition)
	}
	if err := p.ReserveRefund("", mustMoney(t, 100, "EUR"), testNow); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty refund id error = %v, want %v", err, ErrInvalidArgument)
	}
	if err := p.ReserveRefund("ref_3", mustMoney(t, 100, "USD"), testNow); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("wrong currency error = %v, want %v", err, ErrCurrencyMismatch)
	}
}

func TestReleaseRefundMakesAmountAvailableAgain(t *testing.T) {
	p := capturedTestPayment(t)
	if err := p.ReserveRefund("ref_1", mustMoney(t, 60000, "EUR"), testNow); err != nil {
		t.Fatalf("ReserveRefund() unexpected error = %v", err)
	}
	if err := p.ReleaseRefund("ref_1", mustMoney(t, 60000, "EUR"), testNow.Add(time.Second)); err != nil {
		t.Fatalf("ReleaseRefund() unexpected error = %v", err)
	}
	if p.Status != PaymentCaptured || p.RefundedAmount.MinorUnits != 0 || p.RefundedReservedAmount.MinorUnits != 0 {
		t.Fatalf("after release status/refunded/reserved = %s/%d/%d", p.Status, p.RefundedAmount.MinorUnits, p.RefundedReservedAmount.MinorUnits)
	}
	if err := p.ReserveRefund("ref_2", mustMoney(t, 100000, "EUR"), testNow.Add(2*time.Second)); err != nil {
		t.Fatalf("ReserveRefund() after release unexpected error = %v", err)
	}
	if p.Status != PaymentCaptured || p.RefundedReservedAmount.MinorUnits != 100000 {
		t.Fatalf("reservation after release = %s/%d", p.Status, p.RefundedReservedAmount.MinorUnits)
	}
	if err := p.ReleaseRefund("ref_2", mustMoney(t, 100001, "EUR"), testNow); !errors.Is(err, ErrInsufficientAmount) {
		t.Fatalf("release above reserved error = %v, want %v", err, ErrInsufficientAmount)
	}
}

func TestSettleRefundRequiresReservation(t *testing.T) {
	p := capturedTestPayment(t)
	err := p.SettleRefund("ref_1", mustMoney(t, 10000, "EUR"), testNow)
	if !errors.Is(err, ErrInsufficientAmount) {
		t.Fatalf("settle without reservation error = %v, want %v", err, ErrInsufficientAmount)
	}
	if p.Status != PaymentCaptured || p.RefundedAmount.MinorUnits != 0 {
		t.Fatalf("payment changed after rejected settlement: %s/%d", p.Status, p.RefundedAmount.MinorUnits)
	}
}

func TestRefundLifecycle(t *testing.T) {
	refund, err := NewRefund("ref_1", "ten_1", "pay_1", "stub", mustMoney(t, 25000, "EUR"), "customer request", testNow)
	if err != nil {
		t.Fatalf("NewRefund() unexpected error = %v", err)
	}
	if refund.Status != RefundPending || refund.ReservedAmount.MinorUnits != 25000 {
		t.Fatalf("new refund = %+v", refund)
	}
	if err := refund.BeginProcessing(testNow.Add(time.Second)); err != nil {
		t.Fatalf("BeginProcessing() unexpected error = %v", err)
	}
	if err := refund.ApplyResult(AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_ok"}, testNow.Add(2*time.Second)); err != nil {
		t.Fatalf("ApplyResult() unexpected error = %v", err)
	}
	if refund.Status != RefundSucceeded || refund.ReservedAmount.MinorUnits != 0 || refund.ProviderReference != "ref_ok" {
		t.Fatalf("succeeded refund = %+v", refund)
	}
	if err := refund.ApplyResult(AttemptResult{Status: AttemptSucceeded, ProviderReference: "ref_ok"}, testNow); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("second ApplyResult() error = %v, want %v", err, ErrInvalidTransition)
	}

	unknown, err := NewRefund("ref_2", "ten_1", "pay_1", "stub", mustMoney(t, 25000, "EUR"), "", testNow)
	if err != nil {
		t.Fatalf("NewRefund() unexpected error = %v", err)
	}
	if err := unknown.BeginProcessing(testNow); err != nil {
		t.Fatalf("BeginProcessing() unexpected error = %v", err)
	}
	if err := unknown.ApplyResult(AttemptResult{Status: AttemptUnknown, FailureClass: FailureUnknownOutcome}, testNow); err != nil {
		t.Fatalf("unknown ApplyResult() unexpected error = %v", err)
	}
	if unknown.Status != RefundUnknown || unknown.ReservedAmount.MinorUnits != 25000 {
		t.Fatalf("unknown refund = %+v, want UNKNOWN with reservation", unknown)
	}

	failed, err := NewRefund("ref_3", "ten_1", "pay_1", "stub", mustMoney(t, 25000, "EUR"), "", testNow)
	if err != nil {
		t.Fatalf("NewRefund() unexpected error = %v", err)
	}
	if err := failed.ApplyResult(AttemptResult{Status: AttemptFailed, FailureClass: FailureDeclined}, testNow); err != nil {
		t.Fatalf("failed ApplyResult() unexpected error = %v", err)
	}
	if failed.Status != RefundFailed || failed.ReservedAmount.MinorUnits != 0 || failed.FailureClass != FailureDeclined {
		t.Fatalf("failed refund = %+v", failed)
	}
	if _, err := NewRefund("", "ten_1", "pay_1", "stub", mustMoney(t, 1, "EUR"), "", testNow); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("missing id error = %v, want %v", err, ErrInvalidArgument)
	}
}
