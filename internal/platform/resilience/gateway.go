package resilience

import (
	"context"
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

// Gateway decorates a providers.Gateway with resilience guards.
type Gateway struct {
	inner providers.Gateway
	guard *Guard
}

// NewGateway wraps inner with guard. GetStatus and Capabilities are delegated
// directly so recovery probes and capability reads are not blocked by the
// mutation circuit breaker; they still carry the provider HTTP deadline.
func NewGateway(inner providers.Gateway, guard *Guard) *Gateway {
	return &Gateway{inner: inner, guard: guard}
}

// Authorize implements providers.Gateway.
func (g *Gateway) Authorize(ctx context.Context, req providers.AuthorizeRequest) (providers.OperationResult, error) {
	return g.guard.Execute(ctx, req.ProviderID, func(ctx context.Context) (providers.OperationResult, error) {
		return g.inner.Authorize(ctx, req)
	})
}

// Capture implements providers.Gateway.
func (g *Gateway) Capture(ctx context.Context, req providers.CaptureRequest) (providers.OperationResult, error) {
	return g.guard.Execute(ctx, req.ProviderID, func(ctx context.Context) (providers.OperationResult, error) {
		return g.inner.Capture(ctx, req)
	})
}

// Cancel implements providers.Gateway.
func (g *Gateway) Cancel(ctx context.Context, req providers.CancelRequest) (providers.OperationResult, error) {
	return g.guard.Execute(ctx, req.ProviderID, func(ctx context.Context) (providers.OperationResult, error) {
		return g.inner.Cancel(ctx, req)
	})
}

// Refund implements providers.Gateway.
func (g *Gateway) Refund(ctx context.Context, req providers.RefundRequest) (providers.OperationResult, error) {
	return g.guard.Execute(ctx, req.ProviderID, func(ctx context.Context) (providers.OperationResult, error) {
		return g.inner.Refund(ctx, req)
	})
}

// GetStatus implements providers.Gateway.
func (g *Gateway) GetStatus(ctx context.Context, req providers.StatusRequest) (providers.OperationResult, error) {
	return g.inner.GetStatus(ctx, req)
}

// Capabilities implements providers.Gateway.
func (g *Gateway) Capabilities(ctx context.Context) (providers.Capabilities, error) {
	return g.inner.Capabilities(ctx)
}

// Statement implements providers.StatementClient when the wrapped gateway
// supports statements.
func (g *Gateway) Statement(ctx context.Context, providerID string, from, to time.Time) ([]providers.StatementLine, error) {
	client, ok := g.inner.(providers.StatementClient)
	if !ok {
		return nil, errors.New("resilience: wrapped gateway does not implement StatementClient")
	}
	return client.Statement(ctx, providerID, from, to)
}

var (
	_ providers.Gateway         = (*Gateway)(nil)
	_ providers.StatementClient = (*Gateway)(nil)
)
