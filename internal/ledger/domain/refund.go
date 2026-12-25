package domain

import (
	"fmt"
	"math/big"
)

// RefundFeeReversal returns the part of the captured platform fee that must be
// reversed for a refund. It uses integer arithmetic only: partial refunds
// reverse floor(capturedFee * refundAmount / capturedAmount), and the refund
// that completes the captured amount reverses the remaining fee exactly. The
// cumulative reversed fee never exceeds the captured fee.
func RefundFeeReversal(capturedFee, capturedAmount, alreadyRefunded, alreadyReversedFee, refundAmount Money) (Money, error) {
	if err := capturedAmount.ValidatePositive(); err != nil {
		return Money{}, err
	}
	if err := refundAmount.ValidatePositive(); err != nil {
		return Money{}, err
	}
	for _, amount := range []Money{capturedFee, alreadyRefunded, alreadyReversedFee} {
		if err := amount.ValidateNonNegative(); err != nil {
			return Money{}, err
		}
	}
	currency := capturedAmount.Currency
	for _, amount := range []Money{capturedFee, alreadyRefunded, alreadyReversedFee, refundAmount} {
		if amount.Currency != currency {
			return Money{}, fmt.Errorf("%w: %s and %s", ErrCurrencyMismatch, currency, amount.Currency)
		}
	}
	if capturedFee.MinorUnits > capturedAmount.MinorUnits {
		return Money{}, fmt.Errorf("%w: captured fee %d exceeds captured amount %d", ErrInvalidAmount, capturedFee.MinorUnits, capturedAmount.MinorUnits)
	}
	if alreadyRefunded.MinorUnits > capturedAmount.MinorUnits {
		return Money{}, fmt.Errorf("%w: already refunded %d exceeds captured amount %d", ErrInvalidAmount, alreadyRefunded.MinorUnits, capturedAmount.MinorUnits)
	}
	if alreadyReversedFee.MinorUnits > capturedFee.MinorUnits {
		return Money{}, fmt.Errorf("%w: already reversed fee %d exceeds captured fee %d", ErrInvalidAmount, alreadyReversedFee.MinorUnits, capturedFee.MinorUnits)
	}
	remainingCaptured := capturedAmount.MinorUnits - alreadyRefunded.MinorUnits
	if refundAmount.MinorUnits > remainingCaptured {
		return Money{}, fmt.Errorf("%w: refund %d exceeds remaining captured amount %d", ErrInvalidAmount, refundAmount.MinorUnits, remainingCaptured)
	}

	remainingFee := capturedFee.MinorUnits - alreadyReversedFee.MinorUnits
	reversal := remainingFee
	if refundAmount.MinorUnits != remainingCaptured {
		var product big.Int
		product.Mul(big.NewInt(capturedFee.MinorUnits), big.NewInt(refundAmount.MinorUnits))
		product.Quo(&product, big.NewInt(capturedAmount.MinorUnits))
		reversal = product.Int64()
		if reversal > remainingFee {
			reversal = remainingFee
		}
	}
	return Money{MinorUnits: reversal, Currency: currency}, nil
}
