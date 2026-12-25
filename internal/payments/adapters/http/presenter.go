package paymenthttp

import (
	"encoding/json"
	"net/http"

	"github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/payments/domain"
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
	body, err := json.Marshal(toPaymentResponse(payment))
	if err != nil {
		return application.StoredResponse{}, err
	}
	return application.StoredResponse{
		Status:      status,
		ContentType: "application/json",
		Body:        body,
	}, nil
}
