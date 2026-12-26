package observability

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/ricardober93/nexo/internal/providers"
)

// Gateway instruments provider calls with spans and external latency metrics.
type Gateway struct {
	next providers.Gateway
}

// NewGateway wraps a provider gateway.
func NewGateway(next providers.Gateway) providers.Gateway {
	if next == nil {
		return nil
	}
	return &Gateway{next: next}
}

func secondsStart() time.Time { return time.Now() }

func providerErrorClass(err error) string {
	if err == nil {
		return ""
	}
	var providerErr *providers.Error
	if errors.As(err, &providerErr) {
		return string(providerErr.Class)
	}
	return "INTERNAL"
}

func (g *Gateway) trace(
	ctx context.Context,
	providerID, operation, paymentID string,
	call func(context.Context) (providers.OperationResult, error),
) (providers.OperationResult, error) {
	spanName := "provider." + strings.ToLower(operation)
	ctx, span := StartSpan(ctx, spanName, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
		attribute.String("provider_id", providerID),
		attribute.String("operation", operation),
	))
	if paymentID != "" {
		span.SetAttributes(attribute.String("payment_id", paymentID))
	}
	defer span.End()
	start := secondsStart()
	result, err := call(ctx)
	errorClass := providerErrorClass(err)
	if errorClass == "" {
		errorClass = result.FailureClass
	}
	outcome := result.Status
	if err != nil {
		outcome = "ERROR"
	}
	if outcome == "" {
		outcome = "ERROR"
	}
	if err == nil && result.Status == providers.StatusUnknown {
		span.SetStatus(codes.Error, "provider outcome unknown")
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.SetAttributes(
		attribute.String("provider.status", outcome),
		attribute.String("error_class", errorClass),
	)
	Instruments().RecordProvider(ctx, providerID, operation, outcome, errorClass, time.Since(start))
	return result, err
}

func (g *Gateway) Authorize(ctx context.Context, req providers.AuthorizeRequest) (providers.OperationResult, error) {
	return g.trace(ctx, req.ProviderID, providers.OperationAuthorize, req.PaymentID, func(ctx context.Context) (providers.OperationResult, error) {
		return g.next.Authorize(ctx, req)
	})
}

func (g *Gateway) Capture(ctx context.Context, req providers.CaptureRequest) (providers.OperationResult, error) {
	return g.trace(ctx, req.ProviderID, providers.OperationCapture, req.PaymentID, func(ctx context.Context) (providers.OperationResult, error) {
		return g.next.Capture(ctx, req)
	})
}

func (g *Gateway) Cancel(ctx context.Context, req providers.CancelRequest) (providers.OperationResult, error) {
	return g.trace(ctx, req.ProviderID, providers.OperationCancel, req.PaymentID, func(ctx context.Context) (providers.OperationResult, error) {
		return g.next.Cancel(ctx, req)
	})
}

func (g *Gateway) Refund(ctx context.Context, req providers.RefundRequest) (providers.OperationResult, error) {
	return g.trace(ctx, req.ProviderID, providers.OperationRefund, req.PaymentID, func(ctx context.Context) (providers.OperationResult, error) {
		return g.next.Refund(ctx, req)
	})
}

func (g *Gateway) GetStatus(ctx context.Context, req providers.StatusRequest) (providers.OperationResult, error) {
	return g.trace(ctx, req.ProviderID, "STATUS", "", func(ctx context.Context) (providers.OperationResult, error) {
		return g.next.GetStatus(ctx, req)
	})
}

func (g *Gateway) Capabilities(ctx context.Context) (providers.Capabilities, error) {
	ctx, span := StartSpan(ctx, "provider.capabilities", trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	start := secondsStart()
	caps, err := g.next.Capabilities(ctx)
	outcome := "SUCCEEDED"
	errorClass := ""
	if err != nil {
		outcome = "ERROR"
		errorClass = providerErrorClass(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.SetAttributes(attribute.String("provider_id", caps.ProviderID), attribute.String("operation", "CAPABILITIES"))
	Instruments().RecordProvider(ctx, caps.ProviderID, "CAPABILITIES", outcome, errorClass, time.Since(start))
	return caps, err
}

// Statement instruments provider statement reconciliation when the wrapped
// gateway supports it.
func (g *Gateway) Statement(ctx context.Context, providerID string, from, to time.Time) ([]providers.StatementLine, error) {
	client, ok := g.next.(providers.StatementClient)
	if !ok {
		return nil, errors.New("observability: wrapped gateway does not implement StatementClient")
	}
	ctx, span := StartSpan(ctx, "provider.statement", trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
		attribute.String("provider_id", providerID),
		attribute.String("operation", "STATEMENT"),
	))
	defer span.End()
	start := secondsStart()
	lines, err := client.Statement(ctx, providerID, from, to)
	outcome := "SUCCEEDED"
	errorClass := ""
	if err != nil {
		outcome = "ERROR"
		errorClass = providerErrorClass(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.SetAttributes(attribute.String("provider.status", outcome), attribute.String("error_class", errorClass))
	Instruments().RecordProvider(ctx, providerID, "STATEMENT", outcome, errorClass, time.Since(start))
	return lines, err
}

var (
	_ providers.Gateway         = (*Gateway)(nil)
	_ providers.StatementClient = (*Gateway)(nil)
)
