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

type paymentsPageResponse struct {
	Data       []paymentResponse `json:"data"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

type statusTransitionResponse struct {
	ID         string    `json:"id"`
	PaymentID  string    `json:"payment_id"`
	AttemptID  string    `json:"attempt_id,omitempty"`
	FromStatus string    `json:"from_status,omitempty"`
	ToStatus   string    `json:"to_status"`
	Reason     string    `json:"reason"`
	OccurredAt time.Time `json:"occurred_at"`
}

type providerOperationResponse struct {
	ID                string     `json:"id"`
	PaymentID         string     `json:"payment_id"`
	AttemptID         string     `json:"attempt_id"`
	ProviderID        string     `json:"provider_id"`
	Type              string     `json:"type"`
	State             string     `json:"state"`
	ProviderReference string     `json:"provider_reference,omitempty"`
	ErrorClass        string     `json:"error_class,omitempty"`
	StartedAt         time.Time  `json:"started_at"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
}

type ledgerPostingResponse struct {
	AccountID string   `json:"account_id"`
	Direction string   `json:"direction"`
	Amount    moneyDTO `json:"amount"`
}

type ledgerEntryResponse struct {
	ID          string                  `json:"id"`
	PaymentID   string                  `json:"payment_id"`
	Currency    string                  `json:"currency"`
	SourceType  string                  `json:"source_type"`
	SourceID    string                  `json:"source_id"`
	ReversalOf  string                  `json:"reversal_of"`
	Description string                  `json:"description"`
	Postings    []ledgerPostingResponse `json:"postings"`
	CreatedAt   time.Time               `json:"created_at"`
}

type webhookDeliveryResponse struct {
	ID             string     `json:"id"`
	EndpointID     string     `json:"endpoint_id"`
	EventID        string     `json:"event_id"`
	EventType      string     `json:"event_type"`
	Status         string     `json:"status"`
	Attempts       int        `json:"attempts"`
	NextAttemptAt  time.Time  `json:"next_attempt_at"`
	LastStatusCode int        `json:"last_status_code"`
	LastError      string     `json:"last_error,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
}

type routingExclusionResponse struct {
	ProviderID string `json:"ProviderID"`
	Reason     string `json:"Reason"`
}

type routingDecisionResponse struct {
	Operation     string                     `json:"operation"`
	ProviderID    string                     `json:"provider_id"`
	PolicyID      string                     `json:"policy_id"`
	PolicyVersion int                        `json:"policy_version"`
	Ranked        []string                   `json:"ranked"`
	Excluded      []routingExclusionResponse `json:"excluded"`
	Explanation   string                     `json:"explanation"`
}

type paymentTimelineResponse struct {
	Transitions        []statusTransitionResponse  `json:"transitions"`
	Attempts           []attemptResponse           `json:"attempts"`
	ProviderOperations []providerOperationResponse `json:"provider_operations"`
	LedgerEntries      []ledgerEntryResponse       `json:"ledger_entries"`
	WebhookDeliveries  []webhookDeliveryResponse   `json:"webhook_deliveries"`
	RoutingDecision    *routingDecisionResponse    `json:"routing_decision,omitempty"`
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

func toPaymentsPageResponse(page application.Page[domain.PaymentIntent]) paymentsPageResponse {
	data := make([]paymentResponse, 0, len(page.Data))
	for _, payment := range page.Data {
		data = append(data, toPaymentResponse(payment))
	}
	return paymentsPageResponse{Data: data, NextCursor: page.NextCursor}
}

func toPaymentTimelineResponse(timeline application.PaymentTimeline) paymentTimelineResponse {
	transitions := make([]statusTransitionResponse, 0, len(timeline.Transitions))
	for _, t := range timeline.Transitions {
		transitions = append(transitions, statusTransitionResponse{
			ID: t.ID, PaymentID: t.PaymentID, AttemptID: t.AttemptID,
			FromStatus: string(t.From), ToStatus: string(t.To),
			Reason: t.Reason, OccurredAt: t.OccurredAt.UTC(),
		})
	}
	attempts := make([]attemptResponse, 0, len(timeline.Attempts))
	for _, a := range timeline.Attempts {
		attempts = append(attempts, toAttemptResponse(a))
	}
	operations := make([]providerOperationResponse, 0, len(timeline.ProviderOperations))
	for _, op := range timeline.ProviderOperations {
		operations = append(operations, providerOperationResponse{
			ID: op.ID, PaymentID: op.PaymentID, AttemptID: op.AttemptID,
			ProviderID: op.ProviderID, Type: string(op.Type), State: string(op.State),
			ProviderReference: op.ProviderReference, ErrorClass: op.ErrorClass,
			StartedAt: op.StartedAt.UTC(), FinishedAt: op.FinishedAt,
		})
	}
	entries := make([]ledgerEntryResponse, 0, len(timeline.LedgerEntries))
	for _, entry := range timeline.LedgerEntries {
		postings := make([]ledgerPostingResponse, 0, len(entry.Postings))
		for _, p := range entry.Postings {
			postings = append(postings, ledgerPostingResponse{
				AccountID: p.AccountID, Direction: p.Direction,
				Amount: moneyDTO{MinorUnits: p.MinorUnits, Currency: p.Currency},
			})
		}
		entries = append(entries, ledgerEntryResponse{
			ID: entry.ID, PaymentID: entry.PaymentID, Currency: entry.Currency,
			SourceType: entry.SourceType, SourceID: entry.SourceID,
			ReversalOf: entry.ReversalOf, Description: entry.Description,
			Postings: postings, CreatedAt: entry.CreatedAt.UTC(),
		})
	}
	deliveries := make([]webhookDeliveryResponse, 0, len(timeline.WebhookDeliveries))
	for _, d := range timeline.WebhookDeliveries {
		deliveries = append(deliveries, webhookDeliveryResponse{
			ID: d.ID, EndpointID: d.EndpointID, EventID: d.EventID, EventType: d.EventType,
			Status: d.Status, Attempts: d.Attempts, NextAttemptAt: d.NextAttemptAt.UTC(),
			LastStatusCode: d.LastStatusCode, LastError: d.LastError,
			CreatedAt: d.CreatedAt.UTC(), DeliveredAt: d.DeliveredAt,
		})
	}
	var decision *routingDecisionResponse
	if timeline.RoutingDecision != nil {
		excluded := make([]routingExclusionResponse, 0, len(timeline.RoutingDecision.Excluded))
		for _, e := range timeline.RoutingDecision.Excluded {
			excluded = append(excluded, routingExclusionResponse{ProviderID: e.ProviderID, Reason: e.Reason})
		}
		ranked := timeline.RoutingDecision.Ranked
		if ranked == nil {
			ranked = []string{}
		}
		decision = &routingDecisionResponse{
			Operation: timeline.RoutingDecision.Operation, ProviderID: timeline.RoutingDecision.ProviderID,
			PolicyID: timeline.RoutingDecision.PolicyID, PolicyVersion: timeline.RoutingDecision.PolicyVersion,
			Ranked: ranked, Excluded: excluded, Explanation: timeline.RoutingDecision.Explanation,
		}
	}
	return paymentTimelineResponse{
		Transitions: transitions, Attempts: attempts, ProviderOperations: operations,
		LedgerEntries: entries, WebhookDeliveries: deliveries, RoutingDecision: decision,
	}
}

func refundHTTPStatus(status domain.RefundStatus) int {
	if status.IsFinal() {
		return http.StatusCreated
	}
	return http.StatusAccepted
}
