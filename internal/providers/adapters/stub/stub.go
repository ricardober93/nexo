// Package stub provides an in-memory provider gateway for local development
// and tests. It is replaced by HTTP adapters to the provider simulator in the
// provider-abstraction change.
package stub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	OperationRefund    Operation = "REFUND"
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
	Refund    Outcome
}

// AllSuccess returns an Outcomes where every operation succeeds.
func AllSuccess() Outcomes {
	return Outcomes{Authorize: Success(), Capture: Success(), Cancel: Success(), Refund: Success()}
}

type persistedOperation struct {
	Status            string `json:"status"`
	ProviderReference string `json:"provider_reference,omitempty"`
	FailureClass      string `json:"failure_class,omitempty"`
}

type persistedState struct {
	Processed      map[string]persistedOperation `json:"processed"`
	AuthorizeCalls []string                      `json:"authorize_calls"`
	StatusCalls    []string                      `json:"status_calls"`
}

// Gateway is an in-memory providers.Gateway. Queued outcomes per operation are
// consumed in order before falling back to that operation's default outcome.
// Processed operations are cached by idempotency key, so duplicate calls return
// the original result without processing again.
type Gateway struct {
	mu             sync.Mutex
	defaults       map[Operation]Outcome
	queues         map[Operation][]Outcome
	delays         map[Operation]time.Duration
	processed      map[string]providers.OperationResult
	hooks          map[Operation]func()
	authorizeCalls []string
	statusCalls    []string
	stateFile      string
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
		Refund:    defaultOutcome,
	})
}

// NewWithOutcomes returns a stub with a default outcome per operation.
func NewWithOutcomes(outcomes Outcomes) *Gateway {
	return &Gateway{
		defaults: map[Operation]Outcome{
			OperationAuthorize: outcomes.Authorize,
			OperationCapture:   outcomes.Capture,
			OperationCancel:    outcomes.Cancel,
			OperationRefund:    outcomes.Refund,
		},
		queues:    map[Operation][]Outcome{},
		delays:    map[Operation]time.Duration{},
		processed: map[string]providers.OperationResult{},
		hooks:     map[Operation]func(){},
	}
}

// NewConfigured builds a stub from outcome names and a failure class, matching
// the NEXO_STUB_* configuration consumed by cmd/api and cmd/worker.
func NewConfigured(authorizeOutcome, captureOutcome, cancelOutcome, failureClass string) (*Gateway, error) {
	authorize, err := ParseOutcome("NEXO_STUB_AUTHORIZE_OUTCOME", authorizeOutcome, failureClass)
	if err != nil {
		return nil, err
	}
	capture, err := ParseOutcome("NEXO_STUB_CAPTURE_OUTCOME", captureOutcome, failureClass)
	if err != nil {
		return nil, err
	}
	cancel, err := ParseOutcome("NEXO_STUB_CANCEL_OUTCOME", cancelOutcome, failureClass)
	if err != nil {
		return nil, err
	}
	return NewWithOutcomes(Outcomes{Authorize: authorize, Capture: capture, Cancel: cancel, Refund: Success()}), nil
}

// ParseOutcome translates the configured outcome name into a scripted outcome.
func ParseOutcome(envName, rawOutcome, rawFailureClass string) (Outcome, error) {
	rawOutcome = strings.ToUpper(rawOutcome)
	rawFailureClass = strings.ToUpper(rawFailureClass)
	switch rawOutcome {
	case providers.StatusSucceeded:
		return Success(), nil
	case providers.StatusFailed:
		switch rawFailureClass {
		case providers.FailureDeclined, providers.FailureRejected, providers.FailureUnavailable:
		default:
			return Outcome{}, fmt.Errorf("NEXO_STUB_FAILURE_CLASS: unsupported value %q", rawFailureClass)
		}
		return Outcome{Result: providers.OperationResult{Status: providers.StatusFailed, FailureClass: rawFailureClass}}, nil
	case providers.StatusUnknown:
		return UnknownOutcome(), nil
	default:
		return Outcome{}, fmt.Errorf("%s: unsupported value %q", envName, rawOutcome)
	}
}

// EnableStateFile makes the stub load and persist its processed operations and
// call log to path, so separate processes (API and worker) can share provider
// state in tests. An empty path disables persistence.
func (g *Gateway) EnableStateFile(path string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if path == "" {
		g.stateFile = ""
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read stub state: %w", err)
	}
	if err == nil && len(raw) > 0 {
		var state persistedState
		if err := json.Unmarshal(raw, &state); err != nil {
			return fmt.Errorf("decode stub state: %w", err)
		}
		for key, value := range state.Processed {
			g.processed[key] = providers.OperationResult{
				Status:            value.Status,
				ProviderReference: value.ProviderReference,
				FailureClass:      value.FailureClass,
			}
		}
		g.authorizeCalls = append([]string(nil), state.AuthorizeCalls...)
		g.statusCalls = append([]string(nil), state.StatusCalls...)
	}
	g.stateFile = path
	return nil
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

// SetPostProcessHook registers a hook invoked after the provider processes an
// operation and before the result is returned to the caller. It lets tests
// simulate a crash after the external effect and before the result is persisted.
func (g *Gateway) SetPostProcessHook(operation Operation, hook func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if hook == nil {
		delete(g.hooks, operation)
		return
	}
	g.hooks[operation] = hook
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

// Refund implements providers.Gateway.
func (g *Gateway) Refund(ctx context.Context, req providers.RefundRequest) (providers.OperationResult, error) {
	return g.execute(ctx, OperationRefund, req.IdempotencyKey)
}

// Capabilities implements providers.Gateway.
func (g *Gateway) Capabilities(ctx context.Context) (providers.Capabilities, error) {
	if err := ctx.Err(); err != nil {
		return providers.Capabilities{}, &providers.Error{
			Class:   providers.ErrorClassUnknownOutcome,
			Code:    "CONTEXT_DONE",
			Message: err.Error(),
		}
	}
	return providers.Capabilities{
		ProviderID:     "stub",
		Currencies:     []string{"EUR", "USD"},
		Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund},
		MinAmountMinor: 1,
		MaxAmountMinor: 1_000_000_000_000,
	}, nil
}

// Statement implements providers.StatementClient. The in-memory stub does not
// retain operation metadata, so it exposes an empty statement.
func (g *Gateway) Statement(ctx context.Context, _ string, _, _ time.Time) ([]providers.StatementLine, error) {
	if err := ctx.Err(); err != nil {
		return nil, &providers.Error{
			Class:   providers.ErrorClassUnknownOutcome,
			Code:    "CONTEXT_DONE",
			Message: err.Error(),
		}
	}
	return []providers.StatementLine{}, nil
}

// GetStatus implements providers.Gateway. It returns the stored result for a
// processed key or StatusNotFound when the provider never saw the operation.
func (g *Gateway) GetStatus(ctx context.Context, req providers.StatusRequest) (providers.OperationResult, error) {
	if err := ctx.Err(); err != nil {
		return providers.OperationResult{}, &providers.Error{
			Class:   providers.ErrorClassUnknownOutcome,
			Code:    "CONTEXT_DONE",
			Message: err.Error(),
		}
	}

	g.mu.Lock()
	g.statusCalls = append(g.statusCalls, req.IdempotencyKey)
	result, ok := g.processed[req.IdempotencyKey]
	g.mu.Unlock()

	if err := g.persist(); err != nil {
		return providers.OperationResult{}, fmt.Errorf("stub persist state: %w", err)
	}
	if !ok {
		return providers.OperationResult{Status: providers.StatusNotFound}, nil
	}
	return result, nil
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
	if result, ok := g.processed[idempotencyKey]; ok {
		g.mu.Unlock()
		return result, nil
	}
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

	g.mu.Lock()
	if result, ok := g.processed[idempotencyKey]; ok {
		g.mu.Unlock()
		return result, nil
	}
	result := outcome.Result
	if result.Status == providers.StatusSucceeded && result.ProviderReference == "" {
		result.ProviderReference = "stub_" + idempotencyKey
	}
	if outcome.Err == nil {
		g.processed[idempotencyKey] = result
	}
	if operation == OperationAuthorize {
		g.authorizeCalls = append(g.authorizeCalls, idempotencyKey)
	}
	hook := g.hooks[operation]
	g.mu.Unlock()

	if err := g.persist(); err != nil {
		return providers.OperationResult{}, fmt.Errorf("stub persist state: %w", err)
	}
	if outcome.Err == nil && hook != nil {
		hook()
	}
	return result, outcome.Err
}

func (g *Gateway) persist() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.persistLocked()
}

func (g *Gateway) persistLocked() error {
	if g.stateFile == "" {
		return nil
	}
	state := persistedState{
		Processed:      make(map[string]persistedOperation, len(g.processed)),
		AuthorizeCalls: append([]string(nil), g.authorizeCalls...),
		StatusCalls:    append([]string(nil), g.statusCalls...),
	}
	for key, result := range g.processed {
		state.Processed[key] = persistedOperation{
			Status:            result.Status,
			ProviderReference: result.ProviderReference,
			FailureClass:      result.FailureClass,
		}
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode stub state: %w", err)
	}
	dir := filepath.Dir(g.stateFile)
	tmp, err := os.CreateTemp(dir, ".stub-state-*")
	if err != nil {
		return fmt.Errorf("create stub state temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write stub state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close stub state: %w", err)
	}
	if err := os.Rename(tmpName, g.stateFile); err != nil {
		return fmt.Errorf("replace stub state: %w", err)
	}
	return nil
}
