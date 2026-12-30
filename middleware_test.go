package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// namedMiddleware records every entry and exit so a test can compare the
// executed order with the descriptor's order.
func namedMiddleware(order *[]string, name string) MiddlewareSpec {
	return MiddlewareSpec{
		Name: name,
		Middleware: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				*order = append(*order, name)
				next.ServeHTTP(w, req)
				*order = append(*order, "after:"+name)
			})
		},
	}
}

// TestDescriptorListsMiddlewareInExecutionOrder is the first acceptance
// criterion: the descriptor order and the order the middleware actually run
// are the same list, global specs first and route specs second.
func TestDescriptorListsMiddlewareInExecutionOrder(t *testing.T) {
	t.Parallel()

	var order []string
	router := NewRouter(Config{})
	router.Use(namedMiddleware(&order, "recover"), namedMiddleware(&order, "request_id"))
	route := router.Get[emptyRequest, emptyResponse]("/ordered", func(context.Context, emptyRequest) (emptyResponse, error) {
		order = append(order, "handler")
		return emptyResponse{}, nil
	}).Name("ordered").Use(namedMiddleware(&order, "audit"), namedMiddleware(&order, "tenant"))

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	rec := serve(t, router, http.MethodGet, "/ordered", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ordered status: got %d, want 200", rec.Code)
	}

	wantExecuted := []string{
		"recover", "request_id", "audit", "tenant",
		"handler",
		"after:tenant", "after:audit", "after:request_id", "after:recover",
	}
	if !slices.Equal(order, wantExecuted) {
		t.Fatalf("middleware execution order: got %v, want %v", order, wantExecuted)
	}

	descriptor := route.Descriptor().Middleware
	wantDescriptor := []string{"recover", "request_id", "audit", "tenant"}
	if !slices.Equal(descriptor, wantDescriptor) {
		t.Fatalf("descriptor middleware: got %v, want %v", descriptor, wantDescriptor)
	}
	// The descriptor order is the inbound half of the execution it describes.
	if !slices.Equal(descriptor, order[:len(descriptor)]) {
		t.Errorf("descriptor order %v does not match execution order %v", descriptor, order)
	}
}

// TestUnnamedMiddlewareFailsValidation keeps the ordered chain printable: a
// spec without a name is a registration problem, not an anonymous wrapper.
func TestUnnamedMiddlewareFailsValidation(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Use(MiddlewareSpec{Middleware: noop})
	router.Get[emptyRequest, emptyResponse]("/a", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("a").Use(MiddlewareSpec{Middleware: noop})

	err := router.Validate()
	if err == nil {
		t.Fatal("Validate: got nil, want unnamed middleware errors")
	}
	if count := strings.Count(err.Error(), "unnamed"); count != 2 {
		t.Errorf("unnamed middleware errors: got %d, want 2 (%v)", count, err)
	}
	if !errors.Is(err, ErrInvalidRoute) {
		t.Errorf("unnamed middleware error does not wrap ErrInvalidRoute: %v", err)
	}
}

func TestMiddlewareKeepsPerChainState(t *testing.T) {
	t.Parallel()

	once := MiddlewareSpec{Name: "once", Middleware: func(next http.Handler) http.Handler {
		seen := false
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if seen {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			seen = true
			next.ServeHTTP(w, r)
		})
	}}
	for _, scope := range []string{"global", "route"} {
		t.Run(scope, func(t *testing.T) {
			router := NewRouter(Config{})
			route := router.Handle(http.MethodGet, "/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			if scope == "global" {
				router.Use(once)
			} else {
				route.Use(once)
			}
			for _, want := range []int{http.StatusNoContent, http.StatusTooManyRequests} {
				if got := serve(t, router, http.MethodGet, "/", "").Code; got != want {
					t.Errorf("got %d, want %d", got, want)
				}
			}
		})
	}
}

// TestRequestPastDeadlineCancelsHandlerContext is the second acceptance
// criterion: a request that outlives RequestTimeout has its handler context
// canceled with context.DeadlineExceeded.
func TestRequestPastDeadlineCancelsHandlerContext(t *testing.T) {
	t.Parallel()

	observed := make(chan error, 1)
	router := NewRouter(Config{RequestTimeout: 20 * time.Millisecond})
	router.Get[emptyRequest, emptyResponse]("/slow", func(ctx context.Context, _ emptyRequest) (emptyResponse, error) {
		<-ctx.Done()
		observed <- ctx.Err()
		return emptyResponse{}, NewProblem(http.StatusServiceUnavailable, "REQUEST_TIMEOUT", "Request timed out")
	}).Name("slow")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	rec := serve(t, router, http.MethodGet, "/slow", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("timed out request status: got %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}

	select {
	case err := <-observed:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("handler context error: got %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handler context was not canceled past the deadline")
	}
}

// TestZeroTimeoutAddsNoDeadline proves the timeout is configuration, not an
// ambient default.
func TestZeroTimeoutAddsNoDeadline(t *testing.T) {
	t.Parallel()

	deadline := make(chan bool, 1)
	router := NewRouter(Config{})
	router.Get[emptyRequest, emptyResponse]("/plain", func(ctx context.Context, _ emptyRequest) (emptyResponse, error) {
		_, ok := ctx.Deadline()
		deadline <- ok
		return emptyResponse{}, nil
	}).Name("plain")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	serve(t, router, http.MethodGet, "/plain", "")

	select {
	case ok := <-deadline:
		if ok {
			t.Error("zero RequestTimeout added a deadline to the handler context")
		}
	case <-time.After(time.Second):
		t.Fatal("handler did not run")
	}
}

// TestConfiguredMiddlewarePrecedesNamedChain records that the configuration
// chain (deadline, trusted proxy, CORS) wraps the named chain, and that only
// named specs appear in the descriptor.
func TestConfiguredMiddlewarePrecedesNamedChain(t *testing.T) {
	t.Parallel()

	var deadlineSeen bool
	router := NewRouter(Config{
		RequestTimeout: time.Second,
		CORS:           CORSPolicy{AllowedOrigins: []string{"https://app.test"}},
	})
	router.Use(MiddlewareSpec{
		Name: "observe",
		Middleware: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				_, deadlineSeen = req.Context().Deadline()
				next.ServeHTTP(w, req)
			})
		},
	})
	route := router.Get[emptyRequest, emptyResponse]("/inspected", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("inspected")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/inspected", nil)
	req.Header.Set("Origin", "https://app.test")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if !deadlineSeen {
		t.Error("named middleware ran outside the configured deadline")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.test" {
		t.Errorf("configured CORS did not wrap the named chain: allow-origin %q", got)
	}
	if got := route.Descriptor().Middleware; !slices.Equal(got, []string{"observe"}) {
		t.Errorf("descriptor middleware: got %v, want [observe] (configuration is not a named spec)", got)
	}
}

func TestCORSWithoutPolicyWritesNoHeaders(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, emptyResponse]("/plain", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("plain")

	req := httptest.NewRequest(http.MethodGet, "/plain", nil)
	req.Header.Set("Origin", "https://app.test")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("empty CORS policy wrote Access-Control-Allow-Origin %q", got)
	}
	if got := rec.Header().Get("Vary"); got != "" {
		t.Errorf("empty CORS policy wrote Vary %q", got)
	}
}

func TestCORSAllowsConfiguredOrigin(t *testing.T) {
	t.Parallel()

	router := NewRouter(corsConfig(false))
	router.Get[emptyRequest, emptyResponse]("/thing", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("thing")

	req := httptest.NewRequest(http.MethodGet, "/thing", nil)
	req.Header.Set("Origin", "https://app.test")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("preflight-free GET status: got %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.test" {
		t.Errorf("Access-Control-Allow-Origin: got %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Errorf("credentials header written without AllowCredentials: %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "" {
		t.Errorf("methods header written on a non-preflight request: %q", got)
	}
}

func TestCORSRejectsUnlistedOrigin(t *testing.T) {
	t.Parallel()

	router := NewRouter(corsConfig(false))
	router.Get[emptyRequest, emptyResponse]("/thing", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("thing")

	req := httptest.NewRequest(http.MethodGet, "/thing", nil)
	req.Header.Set("Origin", "https://evil.test")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("disallowed origin received Access-Control-Allow-Origin %q", got)
	}
	if got := rec.Header().Values("Vary"); !slices.Contains(got, "Origin") {
		t.Errorf("disallowed origin response does not vary on Origin: %v", got)
	}
}

func TestCORSPreflightAnswersAllowedRequest(t *testing.T) {
	t.Parallel()

	router := NewRouter(corsConfig(true))
	router.Post[emptyRequest, emptyResponse]("/thing", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("thing")

	req := httptest.NewRequest(http.MethodOptions, "/thing", nil)
	req.Header.Set("Origin", "https://app.test")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "content-type, x-tenant")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status: got %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.test" {
		t.Errorf("preflight allow-origin: got %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "GET, POST" {
		t.Errorf("preflight allow-methods: got %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); got != "Content-Type, X-Tenant" {
		t.Errorf("preflight allow-headers: got %q", got)
	}
	if got := rec.Header().Get("Access-Control-Max-Age"); got != "3600" {
		t.Errorf("preflight max-age: got %q, want 3600", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("preflight allow-credentials: got %q", got)
	}
}

func TestCORSPreflightFallsThroughWhenMethodNotAllowed(t *testing.T) {
	t.Parallel()

	router := NewRouter(corsConfig(false))
	router.Get[emptyRequest, emptyResponse]("/thing", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("thing")

	req := httptest.NewRequest(http.MethodOptions, "/thing", nil)
	req.Header.Set("Origin", "https://app.test")
	req.Header.Set("Access-Control-Request-Method", http.MethodDelete)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code == http.StatusNoContent {
		t.Fatalf("preflight for a disallowed method was answered as success")
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "" {
		t.Errorf("disallowed preflight received allow-methods %q", got)
	}
}

func TestCORSPreflightRejectsUnlistedHeader(t *testing.T) {
	t.Parallel()

	cfg := corsConfig(false)
	router := NewRouter(cfg)
	cfg.CORS.AllowedOrigins[0] = "https://other.test"
	router.Handle(http.MethodPost, "/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodOptions, "/", nil)
	req.Header.Set("Origin", "https://app.test")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "X-Tenant, X-Unlisted")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Access-Control-Allow-Headers") != "" {
		t.Errorf("preflight got %d with headers %v, want 405 without allowed headers", rec.Code, rec.Header())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.test" {
		t.Errorf("router picked up the caller's altered origin list: %q", got)
	}
}

func TestCORSWildcardIsExplicit(t *testing.T) {
	t.Parallel()

	open := NewRouter(Config{CORS: CORSPolicy{AllowedOrigins: []string{"*"}}})
	open.Get[emptyRequest, emptyResponse]("/thing", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("thing")
	req := httptest.NewRequest(http.MethodGet, "/thing", nil)
	req.Header.Set("Origin", "https://anywhere.test")
	rec := httptest.NewRecorder()
	open.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("explicit wildcard allow-origin: got %q, want *", got)
	}

	credentialed := NewRouter(Config{CORS: CORSPolicy{AllowedOrigins: []string{"*"}, AllowCredentials: true}})
	credentialed.Get[emptyRequest, emptyResponse]("/thing", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("thing")
	if err := credentialed.Validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("credentialed wildcard: Validate = %v, want a config error", err)
	}
	req = httptest.NewRequest(http.MethodGet, "/thing", nil)
	req.Header.Set("Origin", "https://anywhere.test")
	rec = httptest.NewRecorder()
	credentialed.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("invalid CORS policy must not allow an origin: got %q", got)
	}
}

func TestTrustedProxyIsIgnoredForUntrustedPeer(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{TrustedProxies: []string{"10.0.0.0/8"}})
	router.Handle(http.MethodGet, "/who", http.HandlerFunc(writeClient)).Name("who")

	req := httptest.NewRequest(http.MethodGet, "/who", nil)
	req.RemoteAddr = "198.51.100.7:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if got := rec.Body.String(); got != "198.51.100.7:1234|" {
		t.Errorf("untrusted peer request: got %q, want its own address and scheme", got)
	}
}

func TestTrustedProxyRewritesClientAndScheme(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{TrustedProxies: []string{"10.0.0.0/8"}})
	router.Handle(http.MethodGet, "/who", http.HandlerFunc(writeClient)).Name("who")

	req := httptest.NewRequest(http.MethodGet, "/who", nil)
	req.RemoteAddr = "10.1.2.3:9999"
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 10.1.2.3")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if got := rec.Body.String(); got != "203.0.113.9|https" {
		t.Errorf("trusted peer request: got %q, want the forwarded client and scheme", got)
	}
}

func TestTrustedProxyUsesRightmostTrustBoundary(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{TrustedProxies: []string{"10.0.0.0/8"}})
	router.Handle(http.MethodGet, "/who", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(req.RemoteAddr + "|" + req.URL.Scheme + "|" + req.Host))
	}))
	for _, tc := range []struct {
		name, proto, host, want string
		forwarded               []string
	}{
		{
			"nearest untrusted", "http, https", "inner.test, edge.test:443", "203.0.113.8|https|origin.test",
			[]string{"192.0.2.7", "203.0.113.8, 10.1.2.3"},
		},
		{
			"ignore earlier malformed", "https", "edge.test", "203.0.113.8|https|origin.test",
			[]string{"invalid, 203.0.113.8"},
		},
		{
			"malformed boundary and metadata", "http, ftp", "edge.test", "10.1.2.3|http|origin.test",
			[]string{"203.0.113.8, invalid, 10.1.2.3"},
		},
		{"all trusted", "", "", "10.7.7.7|http|origin.test", []string{"10.7.7.7, 10.1.2.3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://origin.test/who", nil)
			req.RemoteAddr = "10.1.2.4:9876"
			req.Header["X-Forwarded-For"] = tc.forwarded
			req.Header.Set("X-Forwarded-Proto", tc.proto)
			req.Header.Set("X-Forwarded-Host", tc.host)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if got := rec.Body.String(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInvalidTrustedProxyIsConfigError(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{TrustedProxies: []string{"10.0.0.0/8", "not-a-cidr", "10.0.0.1"}})
	router.Get[emptyRequest, emptyResponse]("/ok", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("ok")

	err := router.Validate()
	if err == nil {
		t.Fatal("Validate: got nil, want invalid configuration errors")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("Validate error does not wrap ErrInvalidConfig: %v", err)
	}
	if errors.Is(err, ErrInvalidRoute) {
		t.Errorf("invalid configuration was reported as a route error: %v", err)
	}
	var configErr *ConfigError
	if !errors.As(err, &configErr) {
		t.Fatalf("Validate error does not contain *ConfigError: %v", err)
	}
	if configErr.Field != "TrustedProxies" {
		t.Errorf("ConfigError field: got %q, want TrustedProxies", configErr.Field)
	}
}

func writeClient(w http.ResponseWriter, req *http.Request) {
	_, _ = w.Write([]byte(req.RemoteAddr + "|" + req.URL.Scheme))
}

func corsConfig(credentials bool) Config {
	return Config{CORS: CORSPolicy{
		AllowedOrigins:   []string{"https://app.test"},
		AllowedMethods:   []string{http.MethodGet, http.MethodPost},
		AllowedHeaders:   []string{"Content-Type", "X-Tenant"},
		AllowCredentials: credentials,
		MaxAge:           time.Hour,
	}}
}
