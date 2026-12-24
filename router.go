package httpx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// ErrInvalidRoute is wrapped by every registration problem.
var ErrInvalidRoute = errors.New("httpx: invalid route")

// RouteError is one registration problem: an invalid pattern, a duplicate name,
// a duplicate method and pattern, or an unnamed middleware.
type RouteError struct {
	Method  string
	Pattern string
	Problem string
}

// Error renders the route and the problem.
func (e *RouteError) Error() string {
	if e.Method == "" && e.Pattern == "" {
		return "httpx: invalid route: " + e.Problem
	}
	return fmt.Sprintf("httpx: invalid route %s %s: %s", e.Method, e.Pattern, e.Problem)
}

// Unwrap makes every RouteError match errors.Is(err, ErrInvalidRoute).
func (e *RouteError) Unwrap() error {
	return ErrInvalidRoute
}

// Handler is a typed controller: a context, a decoded input and an output or an
// error.
type Handler[In, Out any] func(ctx context.Context, in In) (Out, error)

// Router registers typed routes and serves them over net/http. Registration is
// a build step; once registration is complete a Router is safe for concurrent
// use by net/http.
type Router struct {
	mux        *http.ServeMux
	names      map[string]*Route
	pattern    map[string]*Route
	errs       []error
	global     middlewareChain
	configured []Middleware
	routes     []*Route
	cfg        Config
}

// NewRouter builds an empty router. It never panics on configuration input:
// invalid configuration is recorded and reported by Validate.
func NewRouter(cfg Config) *Router {
	router := &Router{
		mux:     http.NewServeMux(),
		cfg:     cfg.clone(),
		names:   make(map[string]*Route),
		pattern: make(map[string]*Route),
	}
	trusted, errs := parseTrustedProxies(router.cfg.TrustedProxies)
	router.errs = append(router.errs, errs...)
	router.configured = configuredMiddleware(router.cfg, trusted)
	return router
}

// Use appends global middleware in execution order. Global middleware wraps the
// whole mux; route middleware wraps that route inside it.
func (r *Router) Use(specs ...MiddlewareSpec) {
	r.global.append(specs...)
}

// Get registers a typed GET route.
func (r *Router) Get[In, Out any](pattern string, h Handler[In, Out]) *Route {
	return addRoute(r, http.MethodGet, pattern, h)
}

// Post registers a typed POST route.
func (r *Router) Post[In, Out any](pattern string, h Handler[In, Out]) *Route {
	return addRoute(r, http.MethodPost, pattern, h)
}

// Put registers a typed PUT route.
func (r *Router) Put[In, Out any](pattern string, h Handler[In, Out]) *Route {
	return addRoute(r, http.MethodPut, pattern, h)
}

// Patch registers a typed PATCH route.
func (r *Router) Patch[In, Out any](pattern string, h Handler[In, Out]) *Route {
	return addRoute(r, http.MethodPatch, pattern, h)
}

// Delete registers a typed DELETE route.
func (r *Router) Delete[In, Out any](pattern string, h Handler[In, Out]) *Route {
	return addRoute(r, http.MethodDelete, pattern, h)
}

// Handle registers a raw http.Handler under the same descriptor machinery. It
// leaves the typed request and response references empty.
func (r *Router) Handle(method, pattern string, h http.Handler) *Route {
	route := &Route{
		router:          r,
		method:          method,
		pattern:         pattern,
		response:        ResponseDescriptor{ErrorSchema: "application/problem+json"},
		detectedHandler: handlerNameForHTTP(h),
	}
	if h == nil {
		r.errs = append(r.errs, &RouteError{Method: method, Pattern: pattern, Problem: "nil handler"})
	}
	route.handler = h
	r.routes = append(r.routes, route)
	r.register(route)
	return route
}

// ServeHTTP applies the configured chain (deadline, trusted proxy, CORS), then
// global middleware, then delegates matching to the mux. Route middleware is
// applied inside the mux handler, so the execution order is configuration,
// global specs, route specs and finally the handler. The mux owns the pattern
// semantics, so this is standard net/http matching, not a dialect.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	handler := r.global.wrap(http.HandlerFunc(r.dispatch))
	wrapConfigured(r.configured, handler).ServeHTTP(w, req)
}

// dispatch is the innermost handler: the mux, whose registered handlers apply
// their route middleware before the typed handler runs.
func (r *Router) dispatch(w http.ResponseWriter, req *http.Request) {
	r.mux.ServeHTTP(w, req)
}

// Descriptors returns a copy of every registered route descriptor, sorted by
// name, then method, then pattern, so two runs over the same registrations
// produce the same bytes.
func (r *Router) Descriptors() []RouteDescriptor {
	out := make([]RouteDescriptor, 0, len(r.routes))
	for _, route := range r.routes {
		out = append(out, route.Descriptor())
	}
	slices.SortFunc(out, func(a, b RouteDescriptor) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		if c := strings.Compare(a.Method, b.Method); c != 0 {
			return c
		}
		return strings.Compare(a.Pattern, b.Pattern)
	})
	return out
}

// Validate reports every registration problem recorded so far. A nil result
// means the router is internally consistent. Every returned error matches
// errors.Is(err, ErrInvalidRoute).
func (r *Router) Validate() error {
	errs := slices.Clone(r.errs)
	for _, route := range r.routes {
		if route.method == "" || route.pattern == "" {
			errs = append(errs, &RouteError{Method: route.method, Pattern: route.pattern, Problem: "method and pattern are required"})
		}
		errs = append(errs, route.middleware.validate(route)...)
		for _, permission := range route.permissions {
			switch {
			case strings.TrimSpace(permission) == "":
				errs = append(errs, &RouteError{Method: route.method, Pattern: route.pattern, Problem: "permission must not be empty"})
			case permission != strings.TrimSpace(permission):
				errs = append(errs, &RouteError{
					Method:  route.method,
					Pattern: route.pattern,
					Problem: fmt.Sprintf("permission %q must not have surrounding whitespace", permission),
				})
			}
		}
	}
	errs = append(errs, r.global.validate(nil)...)
	return errors.Join(errs...)
}

func addRoute[In, Out any](r *Router, method, pattern string, h Handler[In, Out]) *Route {
	route := &Route{
		router:          r,
		method:          method,
		pattern:         pattern,
		request:         describeRequest[In](),
		response:        describeResponse[Out](),
		detectedHandler: handlerNameForTyped(h),
	}
	if h == nil {
		r.errs = append(r.errs, &RouteError{Method: method, Pattern: pattern, Problem: "nil handler"})
	}
	route.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		serveTyped(route, h, w, req)
	})
	r.routes = append(r.routes, route)
	r.register(route)
	return route
}

// register adds the route to the mux. http.ServeMux panics on a malformed or
// conflicting pattern, so the panic is converted into a RouteError here:
// construction never panics on input.
func (r *Router) register(route *Route) {
	if route.handler == nil || route.method == "" || route.pattern == "" {
		return
	}
	key := route.method + " " + route.pattern
	if previous, ok := r.pattern[key]; ok {
		r.errs = append(r.errs, &RouteError{
			Method:  route.method,
			Pattern: route.pattern,
			Problem: fmt.Sprintf("duplicate method and pattern (already registered by %s)", previous.name),
		})
		return
	}
	r.pattern[key] = route
	defer func() {
		if recovered := recover(); recovered != nil {
			r.errs = append(r.errs, &RouteError{
				Method:  route.method,
				Pattern: route.pattern,
				Problem: fmt.Sprint(recovered),
			})
		}
	}()
	r.mux.Handle(route.method+" "+route.pattern, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		route.withMiddleware().ServeHTTP(w, req)
	}))
}

func serveTyped[In, Out any](route *Route, h Handler[In, Out], w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	if h == nil {
		route.router.reportError(ctx, route, errNilHandler)
		writeInternalError(w)
		return
	}
	in, bindings, err := bindRequest[In](route, w, req)
	if err != nil {
		route.router.writeError(ctx, route, w, err)
		return
	}
	if route.validate != nil {
		if violations := route.validate(in, bindings); len(violations) > 0 {
			route.router.writeError(ctx, route, w, validationProblem(violations))
			return
		}
	}
	out, err := h(ctx, in)
	if err != nil {
		route.router.writeError(ctx, route, w, err)
		return
	}
	route.router.writeOutput(ctx, w, route, out, route.status)
}

// errNilHandler is the error reported to OnError when a typed route has no
// handler.
var errNilHandler = errors.New("httpx: nil handler")

// reportError hands err to the configured OnError callback under the route's
// name, method and pattern, never the request path. OnError may run on many
// requests at once.
func (r *Router) reportError(ctx context.Context, route *Route, err error) {
	if r.cfg.OnError == nil || err == nil {
		return
	}
	info := RouteInfo{}
	if route != nil {
		info = RouteInfo{Name: route.name, Method: route.method, Pattern: route.pattern}
	}
	r.cfg.OnError(ctx, info, err)
}

// writeError renders a handler error as a problem response and reports 5xx
// errors to OnError with the original error, including a wrapped *Problem. A
// write failure after the response started is reported wrapped in
// ErrResponseInterrupted, even for a 4xx problem.
func (r *Router) writeError(ctx context.Context, route *Route, w http.ResponseWriter, err error) {
	if problem, ok := errors.AsType[*Problem](err); ok {
		status := problem.StatusCode()
		tracker := &responseTracker{ResponseWriter: w}
		writeErr := problem.WriteTo(tracker)
		if writeErr == nil {
			if status >= 500 {
				r.reportError(ctx, route, err)
			}
			return
		}
		if tracker.wroteHeader {
			var original error
			if status >= 500 {
				original = err
			}
			r.reportError(ctx, route, interruptedError(original, writeErr))
			return
		}
		if status >= 500 {
			r.reportError(ctx, route, err)
		} else {
			r.reportError(ctx, route, writeErr)
		}
		writeInternalError(w)
		return
	}
	r.reportError(ctx, route, err)
	writeInternalError(w)
}

// Route is a registered route and its mutable descriptor fields. Builder
// methods return the route so a registration reads as one expression.
type Route struct {
	handler         http.Handler
	router          *Router
	validate        routeValidation
	method          string
	name            string
	pattern         string
	ratePolicy      string
	symbol          string
	detectedHandler string
	response        ResponseDescriptor
	request         RequestDescriptor
	middleware      middlewareChain
	permissions     []string
	source          SourceRange
	status          int
	symbolSet       bool
}

// Name sets the stable route name used in the descriptor and graph ID. A name
// already used by another route is recorded as a registration problem.
func (r *Route) Name(name string) *Route {
	if r.router != nil {
		if r.name != "" && r.router.names[r.name] == r {
			delete(r.router.names, r.name)
		}
		if name != "" {
			if previous, ok := r.router.names[name]; ok && previous != r {
				r.router.errs = append(r.router.errs, &RouteError{
					Method:  r.method,
					Pattern: r.pattern,
					Problem: fmt.Sprintf("duplicate route name %q (already used by %s %s)", name, previous.method, previous.pattern),
				})
			} else {
				r.router.names[name] = r
			}
		}
	}
	r.name = name
	return r
}

// HandlerSymbol records the handler's source symbol for the descriptor. It
// always wins over the name detected from the registered function.
func (r *Route) HandlerSymbol(symbol string) *Route {
	r.symbol = symbol
	r.symbolSet = true
	return r
}

// Status sets the success status for a typed output. A *Problem returned as an
// error carries its own status and is not overridden by this value.
func (r *Route) Status(code int) *Route {
	r.status = code
	return r
}

// RequirePermission records an authorization requirement. It does not enforce
// one; the security layer does. An empty permission or one with surrounding
// whitespace is reported by Validate.
func (r *Route) RequirePermission(permission string) *Route {
	r.permissions = append(r.permissions, permission)
	return r
}

// RatePolicy records the rate policy identifier for the descriptor.
func (r *Route) RatePolicy(policy string) *Route {
	r.ratePolicy = policy
	return r
}

// Use appends route-scoped middleware in execution order.
func (r *Route) Use(specs ...MiddlewareSpec) *Route {
	r.middleware.append(specs...)
	return r
}

// Origin supplies the source range of the registration. A caller that generates
// descriptors can record where the route is declared; without it the range
// stays zero, which means "not statically located", never "verified".
func (r *Route) Origin(source SourceRange) *Route {
	r.source = source
	return r
}

// Descriptor returns a copy of the route description.
func (r *Route) Descriptor() RouteDescriptor {
	response := r.response.clone()
	if r.status != 0 {
		response.Statuses = []int{r.status}
	}
	handler := r.detectedHandler
	if r.symbolSet || r.symbol != "" {
		handler = r.symbol
	}
	return RouteDescriptor{
		SchemaVersion: 1,
		Name:          r.name,
		Method:        r.method,
		Pattern:       r.pattern,
		Handler:       handler,
		Request:       r.request.clone(),
		Response:      response,
		Permissions:   slices.Clone(r.permissions),
		Middleware:    r.middlewareNames(),
		RatePolicy:    r.ratePolicy,
		Source:        r.source,
	}
}

func (r *Route) middlewareNames() []string {
	out := make([]string, 0, len(r.router.global)+len(r.middleware))
	out = append(out, r.router.global.names()...)
	out = append(out, r.middleware.names()...)
	return out
}

func (r *Route) withMiddleware() http.Handler {
	return r.middleware.wrap(r.handler)
}
