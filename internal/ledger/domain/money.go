package domain

import (
	"fmt"
	"math"
)

// Money is an amount expressed in integer minor units of a supported ISO 4217
// currency. It never uses floating point.
type Money struct {
	MinorUnits int64
	Currency   string
}

// supportedCurrencies mirrors the currencies supported by the payments module.
// Ledger keeps its own copy so the domain has no cross-module dependency.
var supportedCurrencies = map[string]struct{}{
	"AUD": {}, "ARS": {}, "BRL": {}, "CAD": {}, "CHF": {}, "CLP": {}, "COP": {},
	"CZK": {}, "DKK": {}, "EUR": {}, "GBP": {}, "HUF": {}, "ISK": {}, "JPY": {},
	"KRW": {}, "MXN": {}, "NOK": {}, "NZD": {}, "PEN": {}, "PLN": {}, "RON": {},
	"SEK": {}, "USD": {},
}

// ParseCurrency validates that raw is an uppercase, supported ISO 4217 code.
func ParseCurrency(raw string) (string, error) {
	if _, ok := supportedCurrencies[raw]; !ok {
		return "", fmt.Errorf("%w: %q", ErrUnsupportedCurrency, raw)
	}
	return raw, nil
}

// NewMoney builds a positive amount in a supported currency.
func NewMoney(minorUnits int64, currency string) (Money, error) {
	if _, err := ParseCurrency(currency); err != nil {
		return Money{}, err
	}
	if minorUnits <= 0 {
		return Money{}, fmt.Errorf("%w: minor units must be positive, got %d", ErrInvalidAmount, minorUnits)
	}
	return Money{MinorUnits: minorUnits, Currency: currency}, nil
}

// ZeroMoney builds a zero amount in a supported currency.
func ZeroMoney(currency string) (Money, error) {
	if _, err := ParseCurrency(currency); err != nil {
		return Money{}, err
	}
	return Money{Currency: currency}, nil
}

// ValidateNonNegative checks the currency and that the amount is not negative.
func (m Money) ValidateNonNegative() error {
	if _, err := ParseCurrency(m.Currency); err != nil {
		return err
	}
	if m.MinorUnits < 0 {
		return fmt.Errorf("%w: minor units cannot be negative, got %d", ErrInvalidAmount, m.MinorUnits)
	}
	return nil
}

// ValidatePositive checks the currency and that the amount is positive.
func (m Money) ValidatePositive() error {
	if err := m.ValidateNonNegative(); err != nil {
		return err
	}
	if m.MinorUnits == 0 {
		return fmt.Errorf("%w: minor units must be positive", ErrInvalidAmount)
	}
	return nil
}

// Add returns the sum of two amounts in the same currency, rejecting overflow.
func (m Money) Add(other Money) (Money, error) {
	if err := m.ValidateNonNegative(); err != nil {
		return Money{}, err
	}
	if err := other.ValidateNonNegative(); err != nil {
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
	if err := m.ValidateNonNegative(); err != nil {
		return Money{}, err
	}
	if err := other.ValidateNonNegative(); err != nil {
		return Money{}, err
	}
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: %s and %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	if other.MinorUnits > m.MinorUnits {
		return Money{}, fmt.Errorf("%w: cannot subtract %d from %d", ErrInvalidAmount, other.MinorUnits, m.MinorUnits)
	}
	return Money{MinorUnits: m.MinorUnits - other.MinorUnits, Currency: m.Currency}, nil
}
