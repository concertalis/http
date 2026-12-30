package httpx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrInvalidConfig is wrapped by every configuration problem NewRouter records.
var ErrInvalidConfig = errors.New("httpx: invalid configuration")

// DefaultMaxBodyBytes is the request body limit, 1 MiB, applied when
// Config.MaxBodyBytes is zero.
const DefaultMaxBodyBytes = 1 << 20

// ConfigError is one configuration problem recorded during router
// construction. NewRouter never panics on configuration input; it records the
// problem so Router.Validate can report it with the rest of the registration
// errors.
type ConfigError struct {
	Field   string
	Value   string
	Problem string
}

// Error renders the field and the problem. A configured value is configuration,
// not request data, so naming it is safe; credentials never enter Config.
func (e *ConfigError) Error() string {
	switch {
	case e.Field == "":
		return "httpx: invalid configuration: " + e.Problem
	case e.Value == "":
		return fmt.Sprintf("httpx: invalid configuration %s: %s", e.Field, e.Problem)
	default:
		return fmt.Sprintf("httpx: invalid configuration %s %q: %s", e.Field, e.Value, e.Problem)
	}
}

// Unwrap makes every ConfigError match errors.Is(err, ErrInvalidConfig).
func (e *ConfigError) Unwrap() error {
	return ErrInvalidConfig
}

// Config is the router construction input. The zero value applies
// DefaultMaxBodyBytes to request bodies and no CORS policy.
//
// Config is passed once to NewRouter; there is no global and no package-level
// default router. A zero value means "unset": zero MaxBodyBytes applies
// DefaultMaxBodyBytes (1 MiB), a positive MaxBodyBytes is the limit, and a
// negative MaxBodyBytes disables the limit explicitly; Validate accepts all
// three values. MaxUploadBytes is reserved for multipart binding, which is not
// implemented in this release, so it has no effect yet. Zero RequestTimeout
// adds no deadline, and an empty TrustedProxies list ignores forwarded headers.
// An empty CORS.AllowedOrigins writes no CORS headers at all. Every
// TrustedProxies entry must be a CIDR prefix; an entry that does not parse is a
// ConfigError in Validate.
type Config struct {
	// OnError receives the error behind every response with status 500 or
	// higher from a typed route, including a 5xx *Problem, a wrapped error, the
	// nil-handler error, a failed JSON encoding and an explicit 5xx Response.
	// It also receives response write failures: a failure before the response
	// started becomes the normal 500, while a failure after it started is
	// wrapped in ErrResponseInterrupted and reported before the router panics
	// with http.ErrAbortHandler, even for a 4xx or success response.
	// OnError may be called by many requests at once. The error is
	// passed as the handler returned it, so errors.Is and errors.AsType work;
	// RouteInfo names the route without the request path. The response still
	// aborts if OnError is nil.
	OnError        func(ctx context.Context, route RouteInfo, err error)
	TrustedProxies []string
	CORS           CORSPolicy
	MaxBodyBytes   int64
	MaxUploadBytes int64
	RequestTimeout time.Duration
}

// RouteInfo identifies the route a response came from. It carries the route's
// name, method and pattern and deliberately omits the request path, which can
// contain personal data.
type RouteInfo struct {
	Name    string
	Method  string
	Pattern string
}

// CORSPolicy is the explicit cross-origin policy. An empty AllowedOrigins
// writes no CORS headers at all rather than a wildcard.
type CORSPolicy struct {
	AllowedOrigins   []string
	AllowedMethods   []string
	AllowedHeaders   []string
	AllowCredentials bool
	MaxAge           time.Duration
}

// clone copies the slices a caller owns, so later mutation of the configuration
// value cannot change a router that is already serving.
func (c Config) clone() Config {
	c.TrustedProxies = slices.Clone(c.TrustedProxies)
	c.CORS.AllowedOrigins = slices.Clone(c.CORS.AllowedOrigins)
	c.CORS.AllowedMethods = slices.Clone(c.CORS.AllowedMethods)
	c.CORS.AllowedHeaders = slices.Clone(c.CORS.AllowedHeaders)
	// OnError is a function value copied with the struct.
	return c
}
