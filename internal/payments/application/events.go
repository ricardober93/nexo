package application

import (
	"context"
	"time"
)

// Event is a confirmed domain event persisted in the transactional outbox.
type Event struct {
	ID            string
	TenantID      string
	AggregateType string
	AggregateID   string
	Type          string
	Version       string
	Payload       []byte
	TraceParent   string
	OccurredAt    time.Time
}

// EventPublisher records domain events in the same transaction as the state
// change that produced them.
type EventPublisher interface {
	Publish(ctx context.Context, events ...Event) error
}
