package payments

import (
	"context"

	paymentsapplication "github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/reconciliation/application"
)

// EvidenceResolver resolves uncertain payments and refunds from evidence.
type EvidenceResolver interface {
	ResolveFromEvidence(ctx context.Context, cmd paymentsapplication.ResolvePaymentCommand) error
}

// Resolver adapts the payments evidence resolver to reconciliation.
type Resolver struct {
	resolver EvidenceResolver
}

// NewResolver builds the reconciliation payment resolver adapter.
func NewResolver(resolver EvidenceResolver) *Resolver {
	return &Resolver{resolver: resolver}
}

// ResolveFromEvidence maps the reconciliation command to the payments contract.
func (r *Resolver) ResolveFromEvidence(ctx context.Context, cmd application.ResolvePaymentCommand) error {
	return r.resolver.ResolveFromEvidence(ctx, paymentsapplication.ResolvePaymentCommand{
		TenantID:          cmd.TenantID,
		PaymentID:         cmd.PaymentID,
		ProviderReference: cmd.ProviderReference,
		Operation:         cmd.Operation,
		Outcome:           cmd.Outcome,
		RefundID:          cmd.RefundID,
	})
}

var _ application.PaymentResolver = (*Resolver)(nil)
