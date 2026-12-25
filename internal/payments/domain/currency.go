package domain

import "fmt"

// Currency is an ISO 4217 currency code supported by Nexo.
type Currency string

// currencyExponents maps supported ISO 4217 codes to the number of decimal
// digits of their minor unit.
var currencyExponents = map[Currency]int{
	"AUD": 2, "ARS": 2, "BRL": 2, "CAD": 2, "CHF": 2, "CLP": 0, "COP": 2, "CZK": 2,
	"DKK": 2, "EUR": 2, "GBP": 2, "HUF": 2, "ISK": 0, "JPY": 0, "KRW": 0, "MXN": 2,
	"NOK": 2, "NZD": 2, "PEN": 2, "PLN": 2, "RON": 2, "SEK": 2, "USD": 2,
}

// ParseCurrency validates that raw is an uppercase, supported ISO 4217 code.
func ParseCurrency(raw string) (Currency, error) {
	c := Currency(raw)
	if _, ok := currencyExponents[c]; !ok {
		return "", fmt.Errorf("%w: %q", ErrUnsupportedCurrency, raw)
	}
	return c, nil
}

// IsSupported reports whether the currency is a supported ISO 4217 code.
func (c Currency) IsSupported() bool {
	_, ok := currencyExponents[c]
	return ok
}

// Exponent returns the number of decimal digits of the currency minor unit.
func (c Currency) Exponent() (int, error) {
	exp, ok := currencyExponents[c]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrUnsupportedCurrency, c)
	}
	return exp, nil
}
