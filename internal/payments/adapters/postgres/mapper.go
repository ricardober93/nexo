package paymentpostgres

import (
	"github.com/ricardober93/nexo/internal/payments/adapters/postgres/paymentstore"
	"github.com/ricardober93/nexo/internal/payments/domain"
)

func toDomainPayment(row paymentstore.PaymentsPaymentIntent) domain.PaymentIntent {
	currency := domain.Currency(row.Currency)
	return domain.PaymentIntent{
		ID:             row.ID,
		TenantID:       row.TenantID,
		MerchantID:     row.MerchantID,
		Reference:      row.Reference,
		Amount:         domain.Money{MinorUnits: row.AmountMinor, Currency: currency},
		Status:         domain.PaymentStatus(row.Status),
		CapturedAmount: domain.Money{MinorUnits: row.CapturedMinor, Currency: currency},
		RefundedAmount: domain.Money{MinorUnits: row.RefundedMinor, Currency: currency},
		Version:        row.Version,
		CreatedAt:      row.CreatedAt.UTC(),
		UpdatedAt:      row.UpdatedAt.UTC(),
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
