package domain

import "time"

// StatusTransition is an immutable record of a payment status change.
type StatusTransition struct {
	ID         string
	TenantID   string
	PaymentID  string
	AttemptID  string
	From       PaymentStatus
	To         PaymentStatus
	Reason     string
	OccurredAt time.Time
}
