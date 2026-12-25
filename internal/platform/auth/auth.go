// Package auth carries the authenticated principal through the request context.
package auth

import (
	"context"

	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
)

// Principal is the identity resolved by an authentication adapter.
type Principal = identitydomain.Principal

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
