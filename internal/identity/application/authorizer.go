package application

import identitydomain "github.com/ricardober93/nexo/internal/identity/domain"

type authorizer struct{}

// NewAuthorizer builds the role and scope authorizer.
func NewAuthorizer() Authorizer {
	return authorizer{}
}

// Allow checks whether the principal has the scope or a role granting action.
func (authorizer) Allow(p identitydomain.Principal, action string) error {
	if action == "" {
		return ErrForbidden
	}
	if p.HasScope(identitydomain.Scope(action)) {
		return nil
	}
	for _, role := range p.Roles {
		if roleAllows(role, action) {
			return nil
		}
	}
	return ErrForbidden
}

func roleAllows(role identitydomain.Role, action string) bool {
	switch role {
	case identitydomain.RoleAdmin:
		return true
	case identitydomain.RoleOperator:
		switch identitydomain.Scope(action) {
		case identitydomain.ScopePaymentsRead, identitydomain.ScopePaymentsWrite,
			identitydomain.ScopeLedgerRead, identitydomain.ScopeReconciliationRead,
			identitydomain.ScopeReconciliationWrite, identitydomain.ScopeWebhooksWrite,
			identitydomain.ScopeRiskRead, identitydomain.ScopeRiskWrite, identitydomain.ScopeRoutingRead, identitydomain.ScopeRoutingWrite:
			return true
		default:
			return false
		}
	case identitydomain.RoleViewer:
		switch identitydomain.Scope(action) {
		case identitydomain.ScopePaymentsRead, identitydomain.ScopeLedgerRead,
			identitydomain.ScopeReconciliationRead, identitydomain.ScopeRiskRead, identitydomain.ScopeRoutingRead:
			return true
		default:
			return false
		}
	default:
		return false
	}
}
