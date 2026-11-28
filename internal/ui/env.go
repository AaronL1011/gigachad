// Package ui holds shared templ components (page shell, primitives) and the request
// context they render with.
package ui

import (
	"context"
	"net/http"

	"github.com/aaronl1011/bootstrap-template/internal/platform/assets"
)

// Env is what every template may need from its surroundings.
type Env struct {
	Assets *assets.Assets
	Dev    bool
}

type envKey struct{}

// WithEnv attaches Env to every request context.
func WithEnv(env Env) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(ContextWithEnv(r.Context(), env)))
		})
	}
}

// ContextWithEnv returns ctx carrying env (for rendering outside a request, e.g. streams).
func ContextWithEnv(ctx context.Context, env Env) context.Context {
	return context.WithValue(ctx, envKey{}, env)
}

// EnvFrom returns the request's Env.
func EnvFrom(ctx context.Context) Env {
	env, _ := ctx.Value(envKey{}).(Env)
	return env
}

// Asset returns the content-hashed URL of a built asset, e.g. Asset(ctx, "app.css").
func Asset(ctx context.Context, name string) string {
	if a := EnvFrom(ctx).Assets; a != nil {
		return a.URL(name)
	}
	return assets.Prefix + name
}

// IsDev reports whether templates should include development helpers.
func IsDev(ctx context.Context) bool { return EnvFrom(ctx).Dev }
