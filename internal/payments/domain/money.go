package domain

import (
	"fmt"
	"math"
)

// Money is a non-negative amount expressed in integer minor units of an
// ISO 4217 currency. It never uses floating point.
type Money struct {
	MinorUnits int64
	Currency   Currency
}

// NewMoney builds a positive amount in a supported currency.
func NewMoney(minorUnits int64, currency string) (Money, error) {
	c, err := ParseCurrency(currency)
	if err != nil {
		return Money{}, err
	}
	if minorUnits <= 0 {
		return Money{}, fmt.Errorf("%w: minor units must be positive, got %d", ErrInvalidAmount, minorUnits)
	}
	return Money{MinorUnits: minorUnits, Currency: c}, nil
}

// ZeroMoney builds a zero amount in a supported currency.
func ZeroMoney(currency Currency) (Money, error) {
	if !currency.IsSupported() {
		return Money{}, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, currency)
	}
	return Money{Currency: currency}, nil
}

// IsZero reports whether the amount is zero.
func (m Money) IsZero() bool {
	return m.MinorUnits == 0
}

// Add returns the sum of two amounts in the same currency, rejecting overflow.
func (m Money) Add(other Money) (Money, error) {
	if err := m.validate(); err != nil {
		return Money{}, err
	}
	if err := other.validate(); err != nil {
		return Money{}, err
	}
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: %s and %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	if m.MinorUnits > math.MaxInt64-other.MinorUnits {
		return Money{}, fmt.Errorf("%w: %d + %d exceeds int64", ErrAmountOverflow, m.MinorUnits, other.MinorUnits)
	}
	return Money{MinorUnits: m.MinorUnits + other.MinorUnits, Currency: m.Currency}, nil
}

// Sub returns the difference of two amounts in the same currency, rejecting
// negative results.
func (m Money) Sub(other Money) (Money, error) {
	if err := m.validate(); err != nil {
		return Money{}, err
	}
	if err := other.validate(); err != nil {
		return Money{}, err
	}
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: %s and %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	if other.MinorUnits > m.MinorUnits {
		return Money{}, fmt.Errorf("%w: cannot subtract %d from %d", ErrInsufficientAmount, other.MinorUnits, m.MinorUnits)
	}
	return Money{MinorUnits: m.MinorUnits - other.MinorUnits, Currency: m.Currency}, nil
}

func (m Money) validate() error {
	if !m.Currency.IsSupported() {
		return fmt.Errorf("%w: %q", ErrUnsupportedCurrency, m.Currency)
	}
	if m.MinorUnits < 0 {
		return fmt.Errorf("%w: minor units cannot be negative, got %d", ErrInvalidAmount, m.MinorUnits)
	}
	return nil
}
