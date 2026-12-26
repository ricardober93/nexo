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

// SelectRoute routes an authorization and returns the selected provider with
// the full deterministic ranking for safe failover.
func (r *Router) SelectRoute(ctx context.Context, cmd paymentsapplication.RouteSelectionCommand) (paymentsapplication.RouteSelection, error) {
	decision, err := r.service.Route(ctx, application.RouteCommand{
		TenantID: cmd.TenantID, PaymentID: cmd.PaymentID, Operation: cmd.Operation,
		Amount:             domain.Amount{MinorUnits: cmd.Amount.MinorUnits, Currency: string(cmd.Amount.Currency)},
		RequiredOperations: cmd.RequiredOperations,
	})
	if err != nil {
		if errors.Is(err, application.ErrNoEligibleProviders) {
			return paymentsapplication.RouteSelection{}, paymentsapplication.ErrNoEligibleProvider
		}
		return paymentsapplication.RouteSelection{}, err
	}
	ranked := append([]string(nil), decision.Ranked...)
	if len(ranked) == 0 && decision.ProviderID != "" {
		ranked = []string{decision.ProviderID}
	}
	if decision.ProviderID != "" && (len(ranked) == 0 || ranked[0] != decision.ProviderID) {
		ranked = append([]string{decision.ProviderID}, ranked...)
	}
	return paymentsapplication.RouteSelection{ProviderID: decision.ProviderID, Ranked: ranked}, nil
}

var _ paymentsapplication.RouteSelector = (*Router)(nil)
