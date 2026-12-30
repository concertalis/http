package httpx

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"time"
)

// Middleware is the standard net/http wrapper shape.
type Middleware func(http.Handler) http.Handler

// MiddlewareSpec names a middleware so descriptor ordering is printable and
// inspectable. An unnamed spec is a RouteError in Validate.
type MiddlewareSpec struct {
	Middleware Middleware
	Name       string
}

// middlewareChain is an ordered list of named middleware. The first element is
// the outermost wrapper and therefore runs first on the way in and last on the
// way out. A descriptor records the same order, so an inspectable chain and an
// executed chain cannot disagree.
type middlewareChain []MiddlewareSpec

// append adds specs at the end of the chain, preserving registration order.
func (c *middlewareChain) append(specs ...MiddlewareSpec) {
	*c = append(*c, specs...)
}

// wrap composes the chain around h. Iterating backwards makes the first spec
// the outermost handler. A nil middleware is skipped, never dereferenced.
func (c middlewareChain) wrap(h http.Handler) http.Handler {
	for _, spec := range slices.Backward(c) {
		if spec.Middleware == nil {
			continue
		}
		h = spec.Middleware(h)
	}
	return h
}

// names renders the chain in execution order. It is the descriptor view of the
// chain, so a caller can compare inspection with behavior directly.
func (c middlewareChain) names() []string {
	out := make([]string, len(c))
	for index, spec := range c {
		out[index] = spec.Name
	}
	return out
}

// validate records a problem for every spec that has no printable name.
func (c middlewareChain) validate(route *Route) []error {
	var errs []error
	for _, spec := range c {
		if spec.Name == "" {
			problem := "unnamed global middleware"
			if route != nil {
				problem = "unnamed route middleware"
			}
			errs = append(errs, &RouteError{Method: methodOf(route), Pattern: patternOf(route), Problem: problem})
		}
	}
	return errs
}

func methodOf(route *Route) string {
	if route == nil {
		return ""
	}
	return route.method
}

func patternOf(route *Route) string {
	if route == nil {
		return ""
	}
	return route.pattern
}

// configuredMiddleware returns the middleware implied by explicit
// configuration, outermost first. Empty configuration yields no middleware:
// there is no ambient timeout, no default CORS policy and no trusted proxy.
func configuredMiddleware(cfg Config, trusted []netip.Prefix) []Middleware {
	out := make([]Middleware, 0, 3)
	if cfg.RequestTimeout > 0 {
		out = append(out, timeoutMiddleware(cfg.RequestTimeout))
	}
	if len(trusted) > 0 {
		out = append(out, trustedProxyMiddleware(trusted))
	}
	if len(cfg.CORS.AllowedOrigins) > 0 && !invalidCredentialedCORS(cfg.CORS) {
		out = append(out, corsMiddleware(cfg.CORS))
	}
	return out
}

// wrapConfigured composes the configured chain around h, first element
// outermost.
func wrapConfigured(middleware []Middleware, h http.Handler) http.Handler {
	for _, wrap := range slices.Backward(middleware) {
		h = wrap(h)
	}
	return h
}

// timeoutMiddleware sets a deadline on the request context. It deliberately
// does not write a response: the deadline cancels the handler's context, and
// the handler or the server decides how to answer. A zero or negative duration
// installs nothing.
func timeoutMiddleware(timeout time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx, cancel := context.WithTimeout(req.Context(), timeout)
			defer cancel()
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	}
}
