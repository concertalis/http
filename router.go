package httpx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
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
	serving    http.Handler
	cfg        Config
	serveOnce  sync.Once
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
	if invalidCredentialedCORS(router.cfg.CORS) {
		router.errs = append(router.errs, &ConfigError{
			Field: "CORS.AllowedOrigins", Value: "*", Problem: "wildcard origins cannot be used with credentials",
		})
	}
	router.configured = configuredMiddleware(router.cfg, trusted)
	return router
}

// Use appends global middleware in execution order. Global middleware wraps the
// whole mux; route middleware wraps that route inside it. Call Use before
// serving the first request.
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
		maxBodyBytes:    r.cfg.MaxBodyBytes,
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
	r.serveOnce.Do(func() {
		r.serving = wrapConfigured(r.configured, r.global.wrap(r.mux))
	})
	r.serving.ServeHTTP(w, req)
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

// Validate checks route registration and configuration. It does not verify
// runtime handler behavior. Route errors match ErrInvalidRoute and
// configuration errors match ErrInvalidConfig.
func (r *Router) Validate() error {
	errs := slices.Clone(r.errs)
	for _, route := range r.routes {
		if route.method == "" || route.pattern == "" {
			errs = append(errs, &RouteError{Method: route.method, Pattern: route.pattern, Problem: "method and pattern are required"})
		}
		errs = append(errs, route.middleware.validate(route)...)
		errs = append(errs, route.validateBindings()...)
		if route.validationErr != nil {
			errs = append(errs, route.validationErr)
		}
		if err := route.statusError(); err != nil {
			errs = append(errs, err)
		}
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
		inputType:       reflect.TypeFor[In](),
		maxBodyBytes:    r.cfg.MaxBodyBytes,
	}
	input := route.inputType
	for input.Kind() == reflect.Pointer {
		input = input.Elem()
	}
	if input.Kind() == reflect.Struct {
		route.fields = describeFields(input)
		route.body = describeBody(input, route.fields)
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
	handler := sync.OnceValue(func() http.Handler { return route.middleware.wrap(route.handler) })
	r.mux.Handle(key, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if route.validationErr != nil {
			r.writeError(req.Context(), route, w, route.validationErr)
			return
		}
		if err := route.statusError(); err != nil {
			r.writeError(req.Context(), route, w, err)
			return
		}
		limit := route.maxBodyBytes
		if limit == 0 {
			limit = DefaultMaxBodyBytes
		}
		if limit > 0 && req.Body != nil && req.Body != http.NoBody {
			req = req.WithContext(req.Context())
			req.Body = http.MaxBytesReader(w, req.Body, limit)
		}
		handler().ServeHTTP(w, req)
	}))
}

func serveTyped[In, Out any](route *Route, h Handler[In, Out], w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	if h == nil {
		route.router.reportError(ctx, route, errNilHandler)
		route.router.writeInternalError(ctx, route, w)
		return
	}
	in, bindings, err := bindRequest[In](route, req)
	if err != nil {
		route.router.writeError(ctx, route, w, err)
		return
	}
	if route.validate != nil {
		if violations := route.validate(&in, bindings); len(violations) > 0 {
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

func (r *Router) abortResponse(ctx context.Context, route *Route, original, writeErr error) {
	r.reportError(ctx, route, interruptedError(original, writeErr))
	panic(http.ErrAbortHandler)
}

// writeError renders a handler error as a problem response and reports 5xx
// errors to OnError with the original error, including a wrapped *Problem. A
// write failure after the response started is reported as ErrResponseInterrupted
// and aborts the response, even for a 4xx problem.
func (r *Router) writeError(ctx context.Context, route *Route, w http.ResponseWriter, err error) {
	if problem, ok := errors.AsType[*Problem](err); ok {
		if problem == nil {
			r.reportError(ctx, route, errors.New("httpx: nil *Problem error"))
			r.writeInternalError(ctx, route, w)
			return
		}
		status := problem.StatusCode()
		tracker := &responseTracker{ResponseWriter: w}
		writeErr := problem.WriteTo(ctx, tracker)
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
			r.abortResponse(ctx, route, original, writeErr)
		}
		if status >= 500 {
			r.reportError(ctx, route, err)
		} else {
			r.reportError(ctx, route, writeErr)
		}
		r.writeInternalError(ctx, route, w)
		return
	}
	r.reportError(ctx, route, err)
	r.writeInternalError(ctx, route, w)
}

// Route is a registered route and its mutable descriptor fields. Builder
// methods return the route so a registration reads as one expression.
type Route struct {
	handler         http.Handler
	router          *Router
	inputType       reflect.Type
	validate        routeValidation
	validationErr   *RouteError
	method          string
	name            string
	pattern         string
	ratePolicy      string
	symbol          string
	detectedHandler string
	response        ResponseDescriptor
	request         RequestDescriptor
	middleware      middlewareChain
	body            bodyShape
	fields          []fieldBinding
	permissions     []string
	source          SourceRange
	status          int
	maxBodyBytes    int64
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

// MaxBodyBytes overrides the router's request body limit for this route. Zero
// selects DefaultMaxBodyBytes; a negative value disables the limit.
func (r *Route) MaxBodyBytes(n int64) *Route {
	r.maxBodyBytes = n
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

// Use appends route-scoped middleware in execution order. Call Use before
// the router starts serving requests.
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

func (r *Route) invalid(problem string) *RouteError {
	return &RouteError{Method: r.method, Pattern: r.pattern, Problem: problem}
}

func (r *Route) statusError() error {
	if r.status != 0 && (r.status < 100 || r.status > 599) {
		return r.invalid(fmt.Sprintf("invalid HTTP status %d", r.status))
	}
	return nil
}
