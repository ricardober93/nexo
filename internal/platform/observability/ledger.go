package observability

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	ledgerdomain "github.com/ricardober93/nexo/internal/ledger/domain"
)

// LedgerPoster instruments capture and refund postings with internal spans and
// internal latency metrics kept apart from provider latency.
type LedgerPoster struct {
	next interface {
		RecordCapture(ctx context.Context, cmd ledgerapplication.RecordCaptureCommand) (ledgerdomain.JournalEntry, error)
		RecordRefund(ctx context.Context, cmd ledgerapplication.RecordRefundCommand) (ledgerdomain.JournalEntry, error)
		PostedCaptureFee(ctx context.Context, tenantID, paymentID, currency string) (ledgerdomain.Money, error)
	}
}

// NewLedgerPoster wraps a ledger poster.
func NewLedgerPoster(next interface {
	RecordCapture(ctx context.Context, cmd ledgerapplication.RecordCaptureCommand) (ledgerdomain.JournalEntry, error)
	RecordRefund(ctx context.Context, cmd ledgerapplication.RecordRefundCommand) (ledgerdomain.JournalEntry, error)
	PostedCaptureFee(ctx context.Context, tenantID, paymentID, currency string) (ledgerdomain.Money, error)
}) *LedgerPoster {
	return &LedgerPoster{next: next}
}

func (p *LedgerPoster) RecordCapture(ctx context.Context, cmd ledgerapplication.RecordCaptureCommand) (ledgerdomain.JournalEntry, error) {
	ctx, span := StartSpan(ctx, "ledger.record_capture", trace.WithAttributes(attribute.String("tenant_id", cmd.TenantID), attribute.String("payment_id", cmd.PaymentID), attribute.String("provider_id", cmd.ProviderID)))
	defer span.End()
	start := time.Now()
	entry, err := p.next.RecordCapture(ctx, cmd)
	outcome := "success"
	if err != nil {
		outcome = "error"
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	Instruments().RecordInternal(ctx, "ledger.record_capture", outcome, time.Since(start))
	return entry, err
}

func (p *LedgerPoster) RecordRefund(ctx context.Context, cmd ledgerapplication.RecordRefundCommand) (ledgerdomain.JournalEntry, error) {
	ctx, span := StartSpan(ctx, "ledger.record_refund", trace.WithAttributes(attribute.String("tenant_id", cmd.TenantID), attribute.String("payment_id", cmd.PaymentID)))
	defer span.End()
	start := time.Now()
	entry, err := p.next.RecordRefund(ctx, cmd)
	outcome := "success"
	if err != nil {
		outcome = "error"
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	Instruments().RecordInternal(ctx, "ledger.record_refund", outcome, time.Since(start))
	return entry, err
}

func (p *LedgerPoster) PostedCaptureFee(ctx context.Context, tenantID, paymentID, currency string) (ledgerdomain.Money, error) {
	return p.next.PostedCaptureFee(ctx, tenantID, paymentID, currency)
}
