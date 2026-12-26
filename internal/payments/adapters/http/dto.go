// Package paymenthttp contains the HTTP adapter for the payments module.
package paymenthttp

import (
	"net/http"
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

type riskReviewRequest struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

type riskExplanationDTO struct {
	RuleID   string `json:"rule_id"`
	RuleType string `json:"rule_type,omitempty"`
	Reason   string `json:"reason"`
}

type riskAssessmentDTO struct {
	Decision      string               `json:"decision"`
	PolicyID      string               `json:"policy_id"`
	PolicyVersion int                  `json:"policy_version"`
	Explanations  []riskExplanationDTO `json:"explanations"`
}

type refundPaymentRequest struct {
	TenantID string   `json:"tenant_id,omitempty"`
	Amount   moneyDTO `json:"amount"`
	Reason   string   `json:"reason"`
}

type paymentResponse struct {
	ID             string             `json:"id"`
	MerchantID     string             `json:"merchant_id"`
	Amount         moneyDTO           `json:"amount"`
	Status         string             `json:"status"`
	CapturedAmount moneyDTO           `json:"captured_amount"`
	RefundedAmount moneyDTO           `json:"refunded_amount"`
	Reference      string             `json:"reference"`
	Version        int64              `json:"version"`
	CreatedAt      time.Time          `json:"created_at"`
	UpdatedAt      time.Time          `json:"updated_at"`
	Risk           *riskAssessmentDTO `json:"risk,omitempty"`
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

type refundResponse struct {
	ID                string    `json:"id"`
	PaymentID         string    `json:"payment_id"`
	ProviderID        string    `json:"provider_id"`
	Amount            moneyDTO  `json:"amount"`
	ReservedAmount    moneyDTO  `json:"reserved_amount"`
	Status            string    `json:"status"`
	ProviderReference string    `json:"provider_reference,omitempty"`
	FailureClass      string    `json:"failure_class,omitempty"`
	Reason            string    `json:"reason"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type refundsPageResponse struct {
	Data       []refundResponse `json:"data"`
	NextCursor string           `json:"next_cursor,omitempty"`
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

func toRiskAssessmentDTO(a application.RiskAssessment) *riskAssessmentDTO {
	explanations := make([]riskExplanationDTO, 0, len(a.Explanations))
	for _, explanation := range a.Explanations {
		explanations = append(explanations, riskExplanationDTO{
			RuleID: explanation.RuleID, RuleType: explanation.RuleType, Reason: explanation.Reason,
		})
	}
	return &riskAssessmentDTO{
		Decision: a.Decision, PolicyID: a.PolicyID, PolicyVersion: a.PolicyVersion,
		Explanations: explanations,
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

func toRefundResponse(r domain.Refund) refundResponse {
	return refundResponse{
		ID:                r.ID,
		PaymentID:         r.PaymentID,
		ProviderID:        r.ProviderID,
		Amount:            toMoneyDTO(r.Amount),
		ReservedAmount:    toMoneyDTO(r.ReservedAmount),
		Status:            string(r.Status),
		ProviderReference: r.ProviderReference,
		FailureClass:      string(r.FailureClass),
		Reason:            r.Reason,
		CreatedAt:         r.CreatedAt.UTC(),
		UpdatedAt:         r.UpdatedAt.UTC(),
	}
}

func toRefundsPageResponse(page application.Page[domain.Refund]) refundsPageResponse {
	data := make([]refundResponse, 0, len(page.Data))
	for _, refund := range page.Data {
		data = append(data, toRefundResponse(refund))
	}
	return refundsPageResponse{Data: data, NextCursor: page.NextCursor}
}

func refundHTTPStatus(status domain.RefundStatus) int {
	if status.IsFinal() {
		return http.StatusCreated
	}
	return http.StatusAccepted
}
