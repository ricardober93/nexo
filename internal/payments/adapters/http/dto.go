// Package paymenthttp contains the HTTP adapter for the payments module.
package paymenthttp

import (
	"time"

	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/payments/domain"
)

type moneyDTO struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type createPaymentRequest struct {
	TenantID   string   `json:"tenant_id,omitempty"`
	MerchantID string   `json:"merchant_id"`
	Amount     moneyDTO `json:"amount"`
	Reference  string   `json:"reference"`
}

type capturePaymentRequest struct {
	TenantID string    `json:"tenant_id,omitempty"`
	Amount   *moneyDTO `json:"amount"`
}

type paymentResponse struct {
	ID             string    `json:"id"`
	MerchantID     string    `json:"merchant_id"`
	Amount         moneyDTO  `json:"amount"`
	Status         string    `json:"status"`
	CapturedAmount moneyDTO  `json:"captured_amount"`
	RefundedAmount moneyDTO  `json:"refunded_amount"`
	Reference      string    `json:"reference"`
	Version        int64     `json:"version"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type attemptResponse struct {
	ID                string    `json:"id"`
	PaymentID         string    `json:"payment_id"`
	ProviderID        string    `json:"provider_id"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	ProviderReference string    `json:"provider_reference,omitempty"`
	FailureClass      string    `json:"failure_class,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type attemptsPageResponse struct {
	Data       []attemptResponse `json:"data"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

func toMoneyDTO(m domain.Money) moneyDTO {
	return moneyDTO{MinorUnits: m.MinorUnits, Currency: string(m.Currency)}
}

func toPaymentResponse(p domain.PaymentIntent) paymentResponse {
	return paymentResponse{
		ID:             p.ID,
		MerchantID:     p.MerchantID,
		Amount:         toMoneyDTO(p.Amount),
		Status:         string(p.Status),
		CapturedAmount: toMoneyDTO(p.CapturedAmount),
		RefundedAmount: toMoneyDTO(p.RefundedAmount),
		Reference:      p.Reference,
		Version:        p.Version,
		CreatedAt:      p.CreatedAt.UTC(),
		UpdatedAt:      p.UpdatedAt.UTC(),
	}
}

func toAttemptResponse(a domain.PaymentAttempt) attemptResponse {
	return attemptResponse{
		ID:                a.ID,
		PaymentID:         a.PaymentID,
		ProviderID:        a.ProviderID,
		Operation:         string(a.Operation),
		Status:            string(a.Status),
		ProviderReference: a.ProviderReference,
		FailureClass:      string(a.FailureClass),
		CreatedAt:         a.CreatedAt.UTC(),
		UpdatedAt:         a.UpdatedAt.UTC(),
	}
}

func toAttemptsPageResponse(page application.Page[domain.PaymentAttempt]) attemptsPageResponse {
	data := make([]attemptResponse, 0, len(page.Data))
	for _, attempt := range page.Data {
		data = append(data, toAttemptResponse(attempt))
	}
	return attemptsPageResponse{Data: data, NextCursor: page.NextCursor}
}
