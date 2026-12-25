package domain

import "errors"

var (
	ErrInvalidArgument     = errors.New("invalid argument")
	ErrInvalidAmount       = errors.New("invalid amount")
	ErrUnsupportedCurrency = errors.New("unsupported currency")
	ErrCurrencyMismatch    = errors.New("currency mismatch")
	ErrAmountOverflow      = errors.New("amount overflow")
	ErrUnbalancedEntry     = errors.New("unbalanced journal entry")
	ErrMixedCurrency       = errors.New("mixed currencies in journal entry")
	ErrInvalidDirection    = errors.New("invalid posting direction")
	ErrInvalidAccountType  = errors.New("invalid account type")
	ErrInvalidSourceType   = errors.New("invalid source type")
)
