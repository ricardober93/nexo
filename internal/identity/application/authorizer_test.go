package application

import (
	"errors"
	"testing"

	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
)

func TestAuthorizerRolesAndScopes(t *testing.T) {
	authorizer := NewAuthorizer()

	viewer := identitydomain.Principal{TenantID: "ten_1", Roles: []identitydomain.Role{identitydomain.RoleViewer}, AuthMethod: "jwt"}
	if err := authorizer.Allow(viewer, string(identitydomain.ScopePaymentsRead)); err != nil {
		t.Fatalf("viewer read payments error = %v", err)
	}
	if err := authorizer.Allow(viewer, string(identitydomain.ScopePaymentsWrite)); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer capture error = %v, want %v", err, ErrForbidden)
	}
	if err := authorizer.Allow(viewer, identitydomain.ActionManageAPIKeys); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer manage api keys error = %v, want %v", err, ErrForbidden)
	}

	operator := identitydomain.Principal{TenantID: "ten_1", Roles: []identitydomain.Role{identitydomain.RoleOperator}, AuthMethod: "jwt"}
	if err := authorizer.Allow(operator, string(identitydomain.ScopeReconciliationWrite)); err != nil {
		t.Fatalf("operator resolve discrepancy error = %v", err)
	}
	if err := authorizer.Allow(operator, string(identitydomain.ScopePaymentsWrite)); err != nil {
		t.Fatalf("operator write payment error = %v", err)
	}
	if err := authorizer.Allow(operator, identitydomain.ActionManageAPIKeys); !errors.Is(err, ErrForbidden) {
		t.Fatalf("operator manage api keys error = %v, want %v", err, ErrForbidden)
	}

	admin := identitydomain.Principal{TenantID: "ten_1", Roles: []identitydomain.Role{identitydomain.RoleAdmin}, AuthMethod: "jwt"}
	if err := authorizer.Allow(admin, identitydomain.ActionManageAPIKeys); err != nil {
		t.Fatalf("admin manage api keys error = %v", err)
	}

	readOnlyKey := identitydomain.Principal{
		TenantID:   "ten_1",
		MerchantID: "mer_1",
		Scopes:     []identitydomain.Scope{identitydomain.ScopePaymentsRead},
		AuthMethod: "api_key",
	}
	if err := authorizer.Allow(readOnlyKey, string(identitydomain.ScopePaymentsRead)); err != nil {
		t.Fatalf("api key read error = %v", err)
	}
	if err := authorizer.Allow(readOnlyKey, string(identitydomain.ScopePaymentsWrite)); !errors.Is(err, ErrForbidden) {
		t.Fatalf("api key refund without scope error = %v, want %v", err, ErrForbidden)
	}

	writeKey := identitydomain.Principal{
		TenantID:   "ten_1",
		MerchantID: "mer_1",
		Scopes:     []identitydomain.Scope{identitydomain.ScopePaymentsWrite},
		AuthMethod: "api_key",
	}
	if err := authorizer.Allow(writeKey, string(identitydomain.ScopePaymentsWrite)); err != nil {
		t.Fatalf("api key write error = %v", err)
	}

	noScopes := identitydomain.Principal{TenantID: "ten_1", AuthMethod: "api_key"}
	if err := authorizer.Allow(noScopes, string(identitydomain.ScopePaymentsRead)); !errors.Is(err, ErrForbidden) {
		t.Fatalf("api key without scopes error = %v, want %v", err, ErrForbidden)
	}
}
