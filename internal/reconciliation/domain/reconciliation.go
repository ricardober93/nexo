// Package domain contains the pure comparison and classification rules for
// reconciliation. It has no infrastructure dependencies.
package domain

import (
	"fmt"
	"strings"
	"time"
)

// RunStatus is the lifecycle state of a reconciliation run.
type RunStatus string

const (
	RunPending   RunStatus = "PENDING"
	RunRunning   RunStatus = "RUNNING"
	RunCompleted RunStatus = "COMPLETED"
	RunFailed    RunStatus = "FAILED"
)

// DiscrepancyType classifies a difference between internal and external data.
type DiscrepancyType string

const (
	DiscrepancyMissingInternal  DiscrepancyType = "MISSING_INTERNAL"
	DiscrepancyMissingExternal  DiscrepancyType = "MISSING_EXTERNAL"
	DiscrepancyAmountMismatch   DiscrepancyType = "AMOUNT_MISMATCH"
	DiscrepancyCurrencyMismatch DiscrepancyType = "CURRENCY_MISMATCH"
	DiscrepancyStatusMismatch   DiscrepancyType = "STATUS_MISMATCH"
)

// DiscrepancyStatus is the resolution state of a discrepancy.
type DiscrepancyStatus string

const (
	DiscrepancyOpen           DiscrepancyStatus = "OPEN"
	DiscrepancyResolvedAuto   DiscrepancyStatus = "RESOLVED_AUTO"
	DiscrepancyResolvedManual DiscrepancyStatus = "RESOLVED_MANUAL"
)

// Run is one reconciliation execution for a tenant, provider and period.
type Run struct {
	ID               string
	TenantID         string
	ProviderID       string
	PeriodStart      time.Time
	PeriodEnd        time.Time
	Status           RunStatus
	Checked          int
	Matched          int
	DiscrepancyCount int
	Error            string
	CreatedAt        time.Time
	StartedAt        *time.Time
	FinishedAt       *time.Time
}

// InternalOperation is one internal provider operation in the reconciliation
// period.
type InternalOperation struct {
	PaymentID         string
	ProviderID        string
	ProviderReference string
	IdempotencyKey    string
	Operation         string
	Status            string
	Currency          string
	AmountMinor       int64
}

// ExternalOperation is one provider statement line persisted as a snapshot.
type ExternalOperation struct {
	ProviderID        string
	ProviderReference string
	IdempotencyKey    string
	Operation         string
	Status            string
	Currency          string
	AmountMinor       int64
	OccurredAt        time.Time
}

// Discrepancy is a classified difference between an internal and external
// operation.
type Discrepancy struct {
	ID          string
	TenantID    string
	RunID       string
	ProviderID  string
	PaymentID   string
	ExternalRef string
	InternalRef string
	Type        DiscrepancyType
	Status      DiscrepancyStatus
	Resolution  string
	ResolvedBy  string
	Reason      string
	CreatedAt   time.Time
	ResolvedAt  *time.Time
}

// Compare matches internal and external operations by provider reference and,
// when absent, by idempotency key, and returns the classified discrepancies.
func Compare(providerID string, internal []InternalOperation, external []ExternalOperation) []Discrepancy {
	usedExternal := make([]bool, len(external))
	discrepancies := make([]Discrepancy, 0)

	// Index external operations by provider reference and idempotency key.
	byReference := make(map[string]int, len(external))
	byKey := make(map[string]int, len(external))
	for i, op := range external {
		if op.ProviderReference != "" {
			byReference[op.ProviderReference] = i
		}
		if op.IdempotencyKey != "" {
			byKey[op.IdempotencyKey] = i
		}
	}

	for _, in := range internal {
		extIndex := -1
		if in.ProviderReference != "" {
			if idx, ok := byReference[in.ProviderReference]; ok && !usedExternal[idx] {
				extIndex = idx
			}
		}
		if extIndex == -1 && in.IdempotencyKey != "" {
			if idx, ok := byKey[in.IdempotencyKey]; ok && !usedExternal[idx] {
				extIndex = idx
			}
		}
		if extIndex == -1 {
			discrepancies = append(discrepancies, Discrepancy{
				ProviderID:  providerID,
				PaymentID:   in.PaymentID,
				ExternalRef: internalRef(in),
				InternalRef: internalRef(in),
				Type:        DiscrepancyMissingExternal,
				Status:      DiscrepancyOpen,
			})
			continue
		}
		usedExternal[extIndex] = true
		ext := external[extIndex]
		internalRefValue := internalRef(in)
		externalRefValue := externalRef(ext)
		if strings.TrimSpace(in.Currency) != strings.TrimSpace(ext.Currency) {
			discrepancies = append(discrepancies, Discrepancy{
				ProviderID:  providerID,
				PaymentID:   in.PaymentID,
				ExternalRef: externalRefValue,
				InternalRef: internalRefValue,
				Type:        DiscrepancyCurrencyMismatch,
				Status:      DiscrepancyOpen,
			})
		}
		if in.AmountMinor != ext.AmountMinor {
			discrepancies = append(discrepancies, Discrepancy{
				ProviderID:  providerID,
				PaymentID:   in.PaymentID,
				ExternalRef: externalRefValue,
				InternalRef: internalRefValue,
				Type:        DiscrepancyAmountMismatch,
				Status:      DiscrepancyOpen,
			})
		}
		if strings.TrimSpace(in.Status) != strings.TrimSpace(ext.Status) {
			discrepancies = append(discrepancies, Discrepancy{
				ProviderID:  providerID,
				PaymentID:   in.PaymentID,
				ExternalRef: externalRefValue,
				InternalRef: internalRefValue,
				Type:        DiscrepancyStatusMismatch,
				Status:      DiscrepancyOpen,
			})
		}
	}

	for i, ext := range external {
		if usedExternal[i] {
			continue
		}
		discrepancies = append(discrepancies, Discrepancy{
			ProviderID:  providerID,
			ExternalRef: externalRef(ext),
			Type:        DiscrepancyMissingInternal,
			Status:      DiscrepancyOpen,
		})
	}
	return discrepancies
}

// MatchedCount returns the number of internal operations that matched an
// external operation without any discrepancy.
func MatchedCount(internal []InternalOperation, discrepancies []Discrepancy) int {
	matched := 0
	for _, in := range internal {
		ref := internalRef(in)
		hasDiscrepancy := false
		for _, d := range discrepancies {
			if d.InternalRef == ref && d.Type != DiscrepancyMissingInternal {
				hasDiscrepancy = true
				break
			}
		}
		if !hasDiscrepancy {
			matched++
		}
	}
	return matched
}

func internalRef(op InternalOperation) string {
	if strings.TrimSpace(op.ProviderReference) != "" {
		return op.ProviderReference
	}
	return op.IdempotencyKey
}

func externalRef(op ExternalOperation) string {
	if strings.TrimSpace(op.ProviderReference) != "" {
		return op.ProviderReference
	}
	return op.IdempotencyKey
}

// ValidateRun validates a run request.
func ValidateRun(tenantID, providerID string, periodStart, periodEnd time.Time) error {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(providerID) == "" {
		return fmt.Errorf("tenant and provider are required")
	}
	if periodStart.IsZero() || periodEnd.IsZero() {
		return fmt.Errorf("period start and end are required")
	}
	if periodEnd.Before(periodStart) {
		return fmt.Errorf("period end must not be before period start")
	}
	return nil
}
