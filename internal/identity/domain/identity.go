// Package domain contains the identity rules, principals, API keys and audit
// records. It has no infrastructure dependencies.
package domain

import "time"

// Role is the role of an authenticated operator.
type Role string

const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

// IsValid reports whether the role is known.
func (r Role) IsValid() bool {
	switch r {
	case RoleAdmin, RoleOperator, RoleViewer:
		return true
	default:
		return false
	}
}

// Scope is a permission granted to an API key.
type Scope string

const (
	ScopePaymentsRead        Scope = "payments:read"
	ScopePaymentsWrite       Scope = "payments:write"
	ScopeLedgerRead          Scope = "ledger:read"
	ScopeReconciliationRead  Scope = "reconciliation:read"
	ScopeReconciliationWrite Scope = "reconciliation:write"
	ScopeWebhooksWrite       Scope = "webhooks:write"
	ScopeRiskRead            Scope = "risk:read"
	ScopeRiskWrite           Scope = "risk:write"
	ScopeRoutingRead         Scope = "routing:read"
	ScopeRoutingWrite        Scope = "routing:write"
)

// IsValid reports whether the scope is known.
func (s Scope) IsValid() bool {
	switch s {
	case ScopePaymentsRead, ScopePaymentsWrite, ScopeLedgerRead,
		ScopeReconciliationRead, ScopeReconciliationWrite,
		ScopeWebhooksWrite, ScopeRiskRead, ScopeRiskWrite, ScopeRoutingRead, ScopeRoutingWrite:
		return true
	default:
		return false
	}
}

// ActionManageAPIKeys is the admin-only action to manage API keys.
const ActionManageAPIKeys = "api_keys:manage"

// Principal is the authenticated identity of a request.
type Principal struct {
	TenantID   string
	Subject    string
	MerchantID string
	Roles      []Role
	Scopes     []Scope
	AuthMethod string
}

// HasRole reports whether the principal has the given role.
func (p Principal) HasRole(role Role) bool {
	for _, current := range p.Roles {
		if current == role {
			return true
		}
	}
	return false
}

// HasScope reports whether the principal has the given scope.
func (p Principal) HasScope(scope Scope) bool {
	for _, current := range p.Scopes {
		if current == scope {
			return true
		}
	}
	return false
}

// APIKey is a merchant integration credential. The secret is never stored or
// returned after creation.
type APIKey struct {
	ID         string
	TenantID   string
	MerchantID string
	Name       string
	Scopes     []Scope
	Prefix     string
	CreatedAt  time.Time
	RevokedAt  *time.Time
	LastUsedAt *time.Time
}

// AuditRecord is an immutable audit entry for a sensitive change.
type AuditRecord struct {
	ID           string
	TenantID     string
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	Metadata     string
	CreatedAt    time.Time
}
