// Package stub provides an in-memory provider gateway for local development
// and tests. It is replaced by HTTP adapters to the provider simulator in the
// provider-abstraction change.
package stub

import (
	"context"
	"sync"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

// Operation identifies which stub behavior is configured.
type Operation string

const (
	OperationAuthorize Operation = "AUTHORIZE"
	OperationCapture   Operation = "CAPTURE"
	OperationCancel    Operation = "CANCEL"
)

// Outcome is a scripted provider response.
type Outcome struct {
	Result providers.OperationResult
	Err    error
}

// Success returns an outcome where the provider processes the operation.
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

// Outcomes groups the default outcome for each operation.
type Outcomes struct {
	Authorize Outcome
	Capture   Outcome
	Cancel    Outcome
}

// AllSuccess returns an Outcomes where every operation succeeds.
func AllSuccess() Outcomes {
	return Outcomes{Authorize: Success(), Capture: Success(), Cancel: Success()}
}

// Gateway is an in-memory providers.Gateway. Queued outcomes per operation are
// consumed in order before falling back to that operation's default outcome.
type Gateway struct {
	mu       sync.Mutex
	defaults map[Operation]Outcome
	queues   map[Operation][]Outcome
	delays   map[Operation]time.Duration
}

// New returns a stub where every operation succeeds.
func New() *Gateway {
	return NewWithOutcomes(AllSuccess())
}

// NewWithOutcome returns a stub whose default outcome is shared by every operation.
func NewWithOutcome(defaultOutcome Outcome) *Gateway {
	return NewWithOutcomes(Outcomes{
		Authorize: defaultOutcome,
		Capture:   defaultOutcome,
		Cancel:    defaultOutcome,
	})
}

// NewWithOutcomes returns a stub with a default outcome per operation.
func NewWithOutcomes(outcomes Outcomes) *Gateway {
	return &Gateway{
		defaults: map[Operation]Outcome{
			OperationAuthorize: outcomes.Authorize,
			OperationCapture:   outcomes.Capture,
			OperationCancel:    outcomes.Cancel,
		},
		queues: map[Operation][]Outcome{},
		delays: map[Operation]time.Duration{},
	}
}

// SetDelay makes an operation wait before returning its outcome, simulating a
// slow provider.
func (g *Gateway) SetDelay(operation Operation, delay time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.delays[operation] = delay
}

// SetDefault changes the default outcome of one operation.
func (g *Gateway) SetDefault(operation Operation, outcome Outcome) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.defaults[operation] = outcome
}

// Enqueue adds outcomes that will be returned by the next calls of an operation.
func (g *Gateway) Enqueue(operation Operation, outcomes ...Outcome) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.queues[operation] = append(g.queues[operation], outcomes...)
}

// Authorize implements providers.Gateway.
func (g *Gateway) Authorize(ctx context.Context, req providers.AuthorizeRequest) (providers.OperationResult, error) {
	return g.execute(ctx, OperationAuthorize, req.IdempotencyKey)
}

// Capture implements providers.Gateway.
func (g *Gateway) Capture(ctx context.Context, req providers.CaptureRequest) (providers.OperationResult, error) {
	return g.execute(ctx, OperationCapture, req.IdempotencyKey)
}

// Cancel implements providers.Gateway.
func (g *Gateway) Cancel(ctx context.Context, req providers.CancelRequest) (providers.OperationResult, error) {
	return g.execute(ctx, OperationCancel, req.IdempotencyKey)
}

func (g *Gateway) execute(ctx context.Context, operation Operation, idempotencyKey string) (providers.OperationResult, error) {
	if err := ctx.Err(); err != nil {
		return providers.OperationResult{}, &providers.Error{
			Class:   providers.ErrorClassUnknownOutcome,
			Code:    "CONTEXT_DONE",
			Message: err.Error(),
		}
	}

	g.mu.Lock()
	outcome, ok := g.defaults[operation]
	if !ok {
		outcome = Success()
	}
	if queue := g.queues[operation]; len(queue) > 0 {
		outcome = queue[0]
		g.queues[operation] = queue[1:]
	}
	delay := g.delays[operation]
	g.mu.Unlock()

	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return providers.OperationResult{}, &providers.Error{
				Class:   providers.ErrorClassUnknownOutcome,
				Code:    "CONTEXT_DONE",
				Message: ctx.Err().Error(),
			}
		case <-timer.C:
		}
	}

	result := outcome.Result
	if result.Status == providers.StatusSucceeded && result.ProviderReference == "" {
		result.ProviderReference = "stub_" + idempotencyKey
	}
	return result, outcome.Err
}
