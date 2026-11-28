// Package identity carries who is making a request, and in which tenant, through
// a context. The default resolver gives everyone one anonymous actor in one tenant.
// The auth module (M2) replaces it.
package identity

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
)

// Principal is the acting identity for a request.
type Principal struct {
	Actor  string // stable user (or agent) identifier
	Tenant string // isolation boundary: data, subjects and streams are scoped to it
}

// Resolver derives a Principal from a request.
type Resolver func(r *http.Request) (Principal, error)

// DefaultTenant is used until an auth module is installed.
const DefaultTenant = "default"

// Anonymous is the default resolver: everyone shares one tenant.
func Anonymous(*http.Request) (Principal, error) {
	return Principal{Actor: "anonymous", Tenant: DefaultTenant}, nil
}

var tenantRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ValidTenant reports whether t is safe to use as a NATS subject token and SQL key.
func ValidTenant(t string) error {
	if !tenantRe.MatchString(t) {
		return fmt.Errorf("identity: invalid tenant %q", t)
	}
	return nil
}

type ctxKey struct{}

// With stores p in ctx.
func With(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// From returns the principal in ctx and whether one was set.
func From(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok
}
