package domain

import "time"

// Endpoint is a registered webhook destination.
type Endpoint struct {
	ID               string
	TenantID         string
	MerchantID       string
	URL              string
	EventTypes       []string
	SecretCiphertext []byte
	Active           bool
	CreatedAt        time.Time
}

// DeliveryStatus is the lifecycle state of a webhook delivery.
type DeliveryStatus string

const (
	DeliveryPending   DeliveryStatus = "PENDING"
	DeliveryDelivered DeliveryStatus = "DELIVERED"
	DeliveryDead      DeliveryStatus = "DEAD"
)

// Delivery is one persisted webhook attempt chain for an event and endpoint.
type Delivery struct {
	ID             string
	TenantID       string
	EndpointID     string
	EventID        string
	EventType      string
	Payload        []byte
	Status         DeliveryStatus
	Attempts       int
	NextAttemptAt  time.Time
	LastStatusCode int
	LastError      string
	LastDurationMS int64
	CreatedAt      time.Time
	DeliveredAt    *time.Time
}

// DeliveryRequest is the HTTP delivery payload and headers.
type DeliveryRequest struct {
	EventID   string
	EventType string
	Payload   []byte
	Timestamp int64
	Signature Signature
}

// DispatchResult is the outcome of one delivery attempt.
type DispatchResult struct {
	StatusCode int
	Err        error
}
