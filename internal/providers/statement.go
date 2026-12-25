package providers

import (
	"context"
	"time"
)

// StatementClient exposes the provider statement needed by reconciliation.
type StatementClient interface {
	Statement(ctx context.Context, providerID string, from, to time.Time) ([]StatementLine, error)
}

// StatementLine is one processed operation in a provider statement.
type StatementLine struct {
	ProviderReference string
	IdempotencyKey    string
	Operation         string
	Status            string
	Currency          string
	AmountMinor       int64
	OccurredAt        time.Time
}
