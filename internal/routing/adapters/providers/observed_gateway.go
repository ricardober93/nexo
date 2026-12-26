package providers

import (
	"context"
	"errors"
	"time"

	providerport "github.com/ricardober93/nexo/internal/providers"
)

// ObservedGateway decorates a provider gateway and records each operation
// outcome in a HealthTracker.
type ObservedGateway struct {
	gateway providerport.Gateway
	tracker *HealthTracker
}

// NewObservedGateway wraps gateway with health observation.
func NewObservedGateway(gateway providerport.Gateway, tracker *HealthTracker) *ObservedGateway {
	return &ObservedGateway{gateway: gateway, tracker: tracker}
}

func (g *ObservedGateway) record(providerID string, started time.Time, result providerport.OperationResult, err error) {
	if g.tracker == nil {
		return
	}
	success := err == nil && result.Status == providerport.StatusSucceeded
	g.tracker.Record(providerID, time.Since(started), success)
}

// Authorize implements providers.Gateway.
func (g *ObservedGateway) Authorize(ctx context.Context, req providerport.AuthorizeRequest) (providerport.OperationResult, error) {
	started := time.Now()
	result, err := g.gateway.Authorize(ctx, req)
	g.record(req.ProviderID, started, result, err)
	return result, err
}

// Capture implements providers.Gateway.
func (g *ObservedGateway) Capture(ctx context.Context, req providerport.CaptureRequest) (providerport.OperationResult, error) {
	started := time.Now()
	result, err := g.gateway.Capture(ctx, req)
	g.record(req.ProviderID, started, result, err)
	return result, err
}

// Cancel implements providers.Gateway.
func (g *ObservedGateway) Cancel(ctx context.Context, req providerport.CancelRequest) (providerport.OperationResult, error) {
	started := time.Now()
	result, err := g.gateway.Cancel(ctx, req)
	g.record(req.ProviderID, started, result, err)
	return result, err
}

// Refund implements providers.Gateway.
func (g *ObservedGateway) Refund(ctx context.Context, req providerport.RefundRequest) (providerport.OperationResult, error) {
	started := time.Now()
	result, err := g.gateway.Refund(ctx, req)
	g.record(req.ProviderID, started, result, err)
	return result, err
}

// GetStatus implements providers.Gateway. Status queries are recovery probes
// and do not change routing health.
func (g *ObservedGateway) GetStatus(ctx context.Context, req providerport.StatusRequest) (providerport.OperationResult, error) {
	return g.gateway.GetStatus(ctx, req)
}

// Capabilities implements providers.Gateway.
func (g *ObservedGateway) Capabilities(ctx context.Context) (providerport.Capabilities, error) {
	return g.gateway.Capabilities(ctx)
}

// Statement implements providers.StatementClient when the wrapped gateway
// supports statements.
func (g *ObservedGateway) Statement(ctx context.Context, providerID string, from, to time.Time) ([]providerport.StatementLine, error) {
	client, ok := g.gateway.(providerport.StatementClient)
	if !ok {
		return nil, errors.New("routing: wrapped gateway does not implement StatementClient")
	}
	return client.Statement(ctx, providerID, from, to)
}

var (
	_ providerport.Gateway         = (*ObservedGateway)(nil)
	_ providerport.StatementClient = (*ObservedGateway)(nil)
)
