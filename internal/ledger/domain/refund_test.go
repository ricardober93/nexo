package domain

import (
	"errors"
	"testing"
)

func refundMoney(t *testing.T, minor int64, currency string) Money {
	t.Helper()
	if minor == 0 {
		m, err := ZeroMoney(currency)
		if err != nil {
			t.Fatalf("ZeroMoney() unexpected error = %v", err)
		}
		return m
	}
	m, err := NewMoney(minor, currency)
	if err != nil {
		t.Fatalf("NewMoney() unexpected error = %v", err)
	}
	return m
}

func TestRefundFeeReversalPartialRefund(t *testing.T) {
	fee, err := RefundFeeReversal(
		refundMoney(t, 3000, "EUR"),
		refundMoney(t, 100000, "EUR"),
		refundMoney(t, 0, "EUR"),
		refundMoney(t, 0, "EUR"),
		refundMoney(t, 25000, "EUR"),
	)
	if err != nil {
		t.Fatalf("RefundFeeReversal() unexpected error = %v", err)
	}
	if fee.MinorUnits != 750 || fee.Currency != "EUR" {
		t.Fatalf("reversal = %+v, want 750 EUR", fee)
	}
}

func TestRefundFeeReversalSuccessiveRefundsExhaustFeeExactly(t *testing.T) {
	capturedFee := refundMoney(t, 3000, "EUR")
	capturedAmount := refundMoney(t, 100000, "EUR")
	var alreadyRefunded, alreadyReversed int64
	refunds := []int64{25000, 25000, 25000, 25000}
	for i, refund := range refunds {
		reversal, err := RefundFeeReversal(
			capturedFee,
			capturedAmount,
			refundMoney(t, alreadyRefunded, "EUR"),
			refundMoney(t, alreadyReversed, "EUR"),
			refundMoney(t, refund, "EUR"),
		)
		if err != nil {
			t.Fatalf("refund %d: RefundFeeReversal() unexpected error = %v", i, err)
		}
		if reversal.MinorUnits < 0 || alreadyReversed+reversal.MinorUnits > capturedFee.MinorUnits {
			t.Fatalf("refund %d: reversal %d exceeds captured fee %d (already reversed %d)", i, reversal.MinorUnits, capturedFee.MinorUnits, alreadyReversed)
		}
		alreadyRefunded += refund
		alreadyReversed += reversal.MinorUnits
		if i < len(refunds)-1 && reversal.MinorUnits != 750 {
			t.Fatalf("refund %d: reversal = %d, want 750", i, reversal.MinorUnits)
		}
	}
	if alreadyRefunded != capturedAmount.MinorUnits {
		t.Fatalf("total refunded = %d, want %d", alreadyRefunded, capturedAmount.MinorUnits)
	}
	if alreadyReversed != capturedFee.MinorUnits {
		t.Fatalf("total reversed fee = %d, want %d", alreadyReversed, capturedFee.MinorUnits)
	}
}

func TestRefundFeeReversalTotalRefundReversesRemainingFee(t *testing.T) {
	reversal, err := RefundFeeReversal(
		refundMoney(t, 3000, "EUR"),
		refundMoney(t, 100000, "EUR"),
		refundMoney(t, 25000, "EUR"),
		refundMoney(t, 750, "EUR"),
		refundMoney(t, 75000, "EUR"),
	)
	if err != nil {
		t.Fatalf("RefundFeeReversal() unexpected error = %v", err)
	}
	if reversal.MinorUnits != 2250 {
		t.Fatalf("reversal = %d, want 2250", reversal.MinorUnits)
	}

	// A single full refund reverses the whole fee.
	reversal, err = RefundFeeReversal(
		refundMoney(t, 3000, "EUR"),
		refundMoney(t, 100000, "EUR"),
		refundMoney(t, 0, "EUR"),
		refundMoney(t, 0, "EUR"),
		refundMoney(t, 100000, "EUR"),
	)
	if err != nil {
		t.Fatalf("full RefundFeeReversal() unexpected error = %v", err)
	}
	if reversal.MinorUnits != 3000 {
		t.Fatalf("full reversal = %d, want 3000", reversal.MinorUnits)
	}
}

func TestRefundFeeReversalIntegerFloorAndRemainder(t *testing.T) {
	capturedFee := refundMoney(t, 1000, "EUR")
	capturedAmount := refundMoney(t, 30000, "EUR")
	first, err := RefundFeeReversal(capturedFee, capturedAmount, refundMoney(t, 0, "EUR"), refundMoney(t, 0, "EUR"), refundMoney(t, 10000, "EUR"))
	if err != nil {
		t.Fatalf("first RefundFeeReversal() unexpected error = %v", err)
	}
	if first.MinorUnits != 333 {
		t.Fatalf("first reversal = %d, want floor 333", first.MinorUnits)
	}
	second, err := RefundFeeReversal(capturedFee, capturedAmount, refundMoney(t, 10000, "EUR"), refundMoney(t, 333, "EUR"), refundMoney(t, 10000, "EUR"))
	if err != nil {
		t.Fatalf("second RefundFeeReversal() unexpected error = %v", err)
	}
	if second.MinorUnits != 333 {
		t.Fatalf("second reversal = %d, want 333", second.MinorUnits)
	}
	final, err := RefundFeeReversal(capturedFee, capturedAmount, refundMoney(t, 20000, "EUR"), refundMoney(t, 666, "EUR"), refundMoney(t, 10000, "EUR"))
	if err != nil {
		t.Fatalf("final RefundFeeReversal() unexpected error = %v", err)
	}
	if final.MinorUnits != 334 {
		t.Fatalf("final reversal = %d, want remaining 334", final.MinorUnits)
	}
	if first.MinorUnits+second.MinorUnits+final.MinorUnits != capturedFee.MinorUnits {
		t.Fatalf("sum of reversals = %d, want %d", first.MinorUnits+second.MinorUnits+final.MinorUnits, capturedFee.MinorUnits)
	}
}

func TestRefundFeeReversalRejectsInvalidInputs(t *testing.T) {
	fee := refundMoney(t, 3000, "EUR")
	captured := refundMoney(t, 100000, "EUR")
	zero := refundMoney(t, 0, "EUR")

	if _, err := RefundFeeReversal(fee, captured, zero, zero, refundMoney(t, 100001, "EUR")); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("refund above remaining error = %v, want %v", err, ErrInvalidAmount)
	}
	if _, err := RefundFeeReversal(fee, captured, refundMoney(t, 25000, "EUR"), refundMoney(t, 750, "EUR"), refundMoney(t, 75001, "EUR")); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("refund above remaining after partial error = %v, want %v", err, ErrInvalidAmount)
	}
	if _, err := RefundFeeReversal(refundMoney(t, 100001, "EUR"), captured, zero, zero, refundMoney(t, 1, "EUR")); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("fee above captured error = %v, want %v", err, ErrInvalidAmount)
	}
	if _, err := RefundFeeReversal(fee, captured, refundMoney(t, 100001, "EUR"), zero, refundMoney(t, 1, "EUR")); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("already refunded above captured error = %v, want %v", err, ErrInvalidAmount)
	}
	if _, err := RefundFeeReversal(fee, captured, zero, refundMoney(t, 3001, "EUR"), refundMoney(t, 1, "EUR")); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("already reversed above fee error = %v, want %v", err, ErrInvalidAmount)
	}
	if _, err := RefundFeeReversal(refundMoney(t, 3000, "USD"), captured, zero, zero, refundMoney(t, 25000, "EUR")); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("currency mismatch error = %v, want %v", err, ErrCurrencyMismatch)
	}
	if _, err := RefundFeeReversal(fee, captured, zero, zero, Money{MinorUnits: 0, Currency: "EUR"}); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("zero refund error = %v, want %v", err, ErrInvalidAmount)
	}
	if _, err := RefundFeeReversal(fee, Money{MinorUnits: 0, Currency: "EUR"}, zero, zero, refundMoney(t, 1, "EUR")); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("zero captured error = %v, want %v", err, ErrInvalidAmount)
	}
}
