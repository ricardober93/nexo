package paymenthttp

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

// Presenter renders payments as HTTP responses and implements the application
// PaymentPresenter port, so stored idempotency snapshots and live responses
// are byte-identical.
type Presenter struct{}

// Created renders a payment created response (201).
func (Presenter) Created(payment domain.PaymentIntent) (application.StoredResponse, error) {
	return renderPayment(http.StatusCreated, payment)
}

// Authorized renders an authorization or cancellation response: 200 for a
// definitive state and 202 for a pending or unknown one.
func (Presenter) Authorized(payment domain.PaymentIntent) (application.StoredResponse, error) {
	return renderPayment(operationStatus(payment.Status), payment)
}

// RiskDenied renders the 422 problem returned when a risk rule denies the
// authorization before any provider call.
func (Presenter) RiskDenied(_ domain.PaymentIntent, risk application.RiskAssessment) (application.StoredResponse, error) {
	details := make([]string, 0, len(risk.Explanations))
	for _, explanation := range risk.Explanations {
		if explanation.Reason != "" {
			details = append(details, explanation.Reason)
		}
	}
	detail := strings.Join(details, "; ")
	if detail == "" {
		detail = "the authorization was denied by the risk policy"
	}
	body, err := json.Marshal(problem.Problem{
		Type:   problem.TypeFor("RISK_DENIED"),
		Title:  "Risk denied",
		Status: http.StatusUnprocessableEntity,
		Detail: detail,
		Code:   "RISK_DENIED",
	})
	if err != nil {
		return application.StoredResponse{}, err
	}
	return application.StoredResponse{
		Status:      http.StatusUnprocessableEntity,
		ContentType: "application/problem+json",
		Body:        body,
	}, nil
}

// RiskHeld renders the 202 response for a payment retained pending manual
// review, including the risk decision and its explanations.
func (Presenter) RiskHeld(payment domain.PaymentIntent, risk application.RiskAssessment) (application.StoredResponse, error) {
	response := toPaymentResponse(payment)
	response.Risk = toRiskAssessmentDTO(risk)
	return renderPaymentResponse(http.StatusAccepted, response)
}

// Refunded renders a refund response: 201 for a definitive state and 202 for
// a pending or unknown one.
func (Presenter) Refunded(refund domain.Refund) (application.StoredResponse, error) {
	body, err := json.Marshal(toRefundResponse(refund))
	if err != nil {
		return application.StoredResponse{}, err
	}
	return application.StoredResponse{
		Status:      refundHTTPStatus(refund.Status),
		ContentType: "application/json",
		Body:        body,
	}, nil
}

func renderPayment(status int, payment domain.PaymentIntent) (application.StoredResponse, error) {
	return renderPaymentResponse(status, toPaymentResponse(payment))
}

func renderPaymentResponse(status int, response paymentResponse) (application.StoredResponse, error) {
	body, err := json.Marshal(response)
	if err != nil {
		return application.StoredResponse{}, err
	}
	return application.StoredResponse{
		Status:      status,
		ContentType: "application/json",
		Body:        body,
	}, nil
}
