package paymentpostgres

import (
	"time"

	"github.com/ricardober93/nexo/internal/payments/adapters/postgres/paymentstore"
	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/payments/domain"
)

type paymentRow struct {
	ID               string
	TenantID         string
	MerchantID       string
	AmountMinor      int64
	Currency         string
	Status           string
	CapturedMinor    int64
	RefundedMinor    int64
	PendingOperation string
	PendingAttemptID string
	Reference        string
	Version          int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (r paymentRow) toDomain() domain.PaymentIntent {
	currency := domain.Currency(r.Currency)
	return domain.PaymentIntent{
		ID:               r.ID,
		TenantID:         r.TenantID,
		MerchantID:       r.MerchantID,
		Reference:        r.Reference,
		Amount:           domain.Money{MinorUnits: r.AmountMinor, Currency: currency},
		Status:           domain.PaymentStatus(r.Status),
		CapturedAmount:   domain.Money{MinorUnits: r.CapturedMinor, Currency: currency},
		RefundedAmount:   domain.Money{MinorUnits: r.RefundedMinor, Currency: currency},
		PendingOperation: domain.AttemptOperation(r.PendingOperation),
		PendingAttemptID: r.PendingAttemptID,
		Version:          r.Version,
		CreatedAt:        r.CreatedAt.UTC(),
		UpdatedAt:        r.UpdatedAt.UTC(),
	}
}

func toDomainPaymentFromGet(row paymentstore.GetPaymentRow) domain.PaymentIntent {
	return paymentRow{
		ID:               row.ID,
		TenantID:         row.TenantID,
		MerchantID:       row.MerchantID,
		AmountMinor:      row.AmountMinor,
		Currency:         row.Currency,
		Status:           row.Status,
		CapturedMinor:    row.CapturedMinor,
		RefundedMinor:    row.RefundedMinor,
		PendingOperation: row.PendingOperation,
		PendingAttemptID: row.PendingAttemptID,
		Reference:        row.Reference,
		Version:          row.Version,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}.toDomain()
}

func toDomainPaymentFromGetForUpdate(row paymentstore.GetPaymentForUpdateRow) domain.PaymentIntent {
	return paymentRow{
		ID:               row.ID,
		TenantID:         row.TenantID,
		MerchantID:       row.MerchantID,
		AmountMinor:      row.AmountMinor,
		Currency:         row.Currency,
		Status:           row.Status,
		CapturedMinor:    row.CapturedMinor,
		RefundedMinor:    row.RefundedMinor,
		PendingOperation: row.PendingOperation,
		PendingAttemptID: row.PendingAttemptID,
		Reference:        row.Reference,
		Version:          row.Version,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}.toDomain()
}

func toDomainIdempotency(row paymentstore.PaymentsIdempotencyKey) application.IdempotencyRecord {
	var hash [32]byte
	copy(hash[:], row.RequestHash)

	var completedAt *time.Time
	if row.CompletedAt != nil {
		t := row.CompletedAt.UTC()
		completedAt = &t
	}
	var leaseExpiresAt *time.Time
	if row.LeaseExpiresAt != nil {
		t := row.LeaseExpiresAt.UTC()
		leaseExpiresAt = &t
	}
	return application.IdempotencyRecord{
		TenantID:            row.TenantID,
		Operation:           row.Operation,
		Key:                 row.IdempotencyKey,
		RequestHash:         hash,
		State:               application.IdempotencyState(row.State),
		ResponseStatus:      int(row.ResponseStatus),
		ResponseContentType: row.ResponseContentType,
		ResponseBody:        row.ResponseBody,
		ResourceID:          row.ResourceID,
		CreatedAt:           row.CreatedAt.UTC(),
		CompletedAt:         completedAt,
		ExpiresAt:           row.ExpiresAt.UTC(),
		OwnerID:             row.OwnerID,
		LeaseExpiresAt:      leaseExpiresAt,
		Attempts:            int(row.Attempts),
	}
}

func toDomainProviderOperation(row paymentstore.PaymentsProviderOperation) application.ProviderOperation {
	var hash [32]byte
	copy(hash[:], row.RequestHash)

	var finishedAt *time.Time
	if row.FinishedAt != nil {
		t := row.FinishedAt.UTC()
		finishedAt = &t
	}
	return application.ProviderOperation{
		ID:                row.ID,
		TenantID:          row.TenantID,
		PaymentID:         row.PaymentID,
		AttemptID:         row.AttemptID,
		ProviderID:        row.ProviderID,
		Type:              domain.AttemptOperation(row.Type),
		IdempotencyKey:    row.IdempotencyKey,
		RequestHash:       hash,
		State:             application.ProviderOperationState(row.State),
		ProviderReference: row.ProviderReference,
		ErrorClass:        row.ErrorClass,
		StartedAt:         row.StartedAt.UTC(),
		FinishedAt:        finishedAt,
	}
}

func toDomainAttempt(row paymentstore.PaymentsAttempt) domain.PaymentAttempt {
	return domain.PaymentAttempt{
		ID:                row.ID,
		TenantID:          row.TenantID,
		PaymentID:         row.PaymentID,
		ProviderID:        row.ProviderID,
		Operation:         domain.AttemptOperation(row.Operation),
		Status:            domain.AttemptStatus(row.Status),
		ProviderReference: row.ProviderReference,
		FailureClass:      domain.FailureClass(row.FailureClass),
		CreatedAt:         row.CreatedAt.UTC(),
		UpdatedAt:         row.UpdatedAt.UTC(),
	}
}
