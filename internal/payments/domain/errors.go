package domain

import "errors"

var (
	ErrInvalidAmount        = errors.New("invalid amount")
	ErrUnsupportedCurrency  = errors.New("unsupported currency")
	ErrCurrencyMismatch     = errors.New("currency mismatch")
	ErrAmountOverflow       = errors.New("amount overflow")
	ErrInsufficientAmount   = errors.New("insufficient amount")
	ErrInvalidTransition    = errors.New("invalid payment transition")
	ErrInvalidArgument      = errors.New("invalid argument")
	ErrInvalidAttemptResult = errors.New("invalid attempt result")
)
