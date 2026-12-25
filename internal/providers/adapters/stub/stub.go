// Package stub provides an in-memory provider gateway for local development
// and tests. It is replaced by HTTP adapters to the provider simulator in the
// provider-abstraction change.
package stub

import (
	"context"
	"sync"

	"github.com/ricardober93/nexo/internal/providers"
)

// Outcome is a scripted provider response.
type Outcome struct {
	Result providers.OperationResult
	Err    error
}

// Success returns an outcome where the provider authorizes the payment.
func Success() Outcome {
	return Outcome{Result: providers.OperationResult{Status: providers.StatusSucceeded}}
}

// Declined returns a definitive decline outcome.
func Declined() Outcome {
	return Outcome{Result: providers.OperationResult{Status: providers.StatusFailed, FailureClass: providers.FailureDeclined}}
}

// UnknownOutcome returns an outcome where the result is uncertain.
func UnknownOutcome() Outcome {
	return Outcome{Result: providers.OperationResult{Status: providers.StatusUnknown, FailureClass: providers.FailureUnknownOutcome}}
}

// Gateway is an in-memory providers.Gateway. Queued outcomes are consumed in
// order before falling back to the default outcome.
type Gateway struct {
	mu             sync.Mutex
	defaultOutcome Outcome
	queue          []Outcome
}

// New returns a stub that authorizes every payment.
func New() *Gateway {
	return NewWithOutcome(Success())
}

// NewWithOutcome returns a stub with a default outcome.
func NewWithOutcome(defaultOutcome Outcome) *Gateway {
	return &Gateway{defaultOutcome: defaultOutcome}
}

// Enqueue adds outcomes that will be returned by the next calls.
func (g *Gateway) Enqueue(outcomes ...Outcome) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.queue = append(g.queue, outcomes...)
}

// Authorize implements providers.Gateway.
func (g *Gateway) Authorize(ctx context.Context, req providers.AuthorizeRequest) (providers.OperationResult, error) {
	if err := ctx.Err(); err != nil {
		return providers.OperationResult{}, &providers.Error{
			Class:   providers.ErrorClassUnknownOutcome,
			Code:    "CONTEXT_DONE",
			Message: err.Error(),
		}
	}

	g.mu.Lock()
	outcome := g.defaultOutcome
	if len(g.queue) > 0 {
		outcome = g.queue[0]
		g.queue = g.queue[1:]
	}
	g.mu.Unlock()

	result := outcome.Result
	if result.Status == providers.StatusSucceeded && result.ProviderReference == "" {
		result.ProviderReference = "stub_" + req.IdempotencyKey
	}
	return result, outcome.Err
}
