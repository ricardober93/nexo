// Package auth carries the authenticated principal through the request context.
package auth

import "context"

// Principal is the identity resolved by an authentication adapter.
type Principal struct {
	TenantID   string
	MerchantID string
	Subject    string
	AuthMethod string
}

type principalKey struct{}

// WithPrincipal stores the principal in the context.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the principal stored in the context, if any.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
