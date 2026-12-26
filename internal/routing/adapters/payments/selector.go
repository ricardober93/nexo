// Package payments adapts routing to the payments application contract.
package payments

import (
	"context"
	"errors"

	paymentsapplication "github.com/ricardober93/nexo/internal/payments/application"
	"github.com/ricardober93/nexo/internal/routing/application"
	"github.com/ricardober93/nexo/internal/routing/domain"
)

// Router selects a provider through RoutingService.
type Router struct{ service *application.RoutingService }

// NewRouter builds the payments route selector adapter.
func NewRouter(service *application.RoutingService) *Router { return &Router{service: service} }

// SelectProvider routes an authorization and maps routing errors.
func (r *Router) SelectProvider(ctx context.Context, cmd paymentsapplication.RouteSelectionCommand) (string, error) {
	decision, err := r.service.Route(ctx, application.RouteCommand{
		TenantID: cmd.TenantID, PaymentID: cmd.PaymentID, Operation: cmd.Operation,
		Amount:             domain.Amount{MinorUnits: cmd.Amount.MinorUnits, Currency: string(cmd.Amount.Currency)},
		RequiredOperations: cmd.RequiredOperations,
	})
	if err != nil {
		if errors.Is(err, application.ErrNoEligibleProviders) {
			return "", paymentsapplication.ErrNoEligibleProvider
		}
		return "", err
	}
	return decision.ProviderID, nil
}

var _ paymentsapplication.RouteSelector = (*Router)(nil)
