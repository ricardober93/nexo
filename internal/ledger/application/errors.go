package application

import "errors"

var (
	ErrEntryNotFound    = errors.New("ledger entry not found")
	ErrAccountNotFound  = errors.New("ledger account not found")
	ErrInvalidCursor    = errors.New("invalid cursor")
	ErrInvalidPeriod    = errors.New("invalid period")
	ErrFeeExceedsAmount = errors.New("fee exceeds captured amount")
)
