package fuegoadapter_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/concertalis/http"
	fuegoadapter "github.com/concertalis/http/adapters/fuego"
	"github.com/go-fuego/fuego"
)

// benchUser is the payload every serialization case encodes, so the comparison
// measures the framework's encoder path rather than a different body.
type benchUser struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	Role  string `json:"role"`
}

var benchPayload = benchUser{
	ID:    "42",
	Name:  "Ada Lovelace",
	Email: "ada@example.test",
	Role:  "engineer",
}

const routeCount = 100

// BenchmarkRouting compares dispatch to one parameterized route while 100
// sibling routes compete for the match. Every case writes 204 and no body, so
// the number is routing and middleware only.
func BenchmarkRouting(b *testing.B) {
	cases := []struct {
		name    string
		target  string
		handler http.Handler
	}{
		{name: "native", target: "/users/42", handler: nativeRouting()},
		{name: "httpx", target: "/users/42", handler: httpxRouting()},
		{name: "fuego", target: "/users/42", handler: fuegoRouting(quietFuegoServer())},
		{name: "fuego-default", target: "/users/42", handler: fuegoRouting(defaultFuegoServer())},
		{name: "fuego-adapter", target: "/api/users/42", handler: adapterRouting()},
	}
	for _, bench := range cases {
		b.Run(bench.name, func(b *testing.B) {
			runRequests(b, bench.handler, bench.target)
		})
	}
}

// BenchmarkSerialization compares encoding the same struct through each
// framework's response path. The request path still matches a parameterized
// route so a framework that resolves path parameters pays for it here.
func BenchmarkSerialization(b *testing.B) {
	cases := []struct {
		name    string
		handler http.Handler
	}{
		{name: "native", handler: nativeSerialization()},
		{name: "httpx", handler: httpxSerialization()},
		{name: "fuego", handler: fuegoSerialization(quietFuegoServer())},
		{name: "fuego-default", handler: fuegoSerialization(defaultFuegoServer())},
	}
	for _, bench := range cases {
		b.Run(bench.name, func(b *testing.B) {
			runRequests(b, bench.handler, "/users/42")
		})
	}
}

func runRequests(b *testing.B, handler http.Handler, target string) {
	b.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept", "application/json")
	writer := &discardWriter{}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		writer.reset()
		handler.ServeHTTP(writer, req)
	}
}

// discardWriter is a bodyless ResponseWriter so a benchmark does not measure
// recorder growth. Header storage is reused between iterations.
type discardWriter struct {
	header http.Header
}

func (w *discardWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *discardWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func (w *discardWriter) WriteHeader(int) {}

func (w *discardWriter) Flush() {}

func (w *discardWriter) reset() {
	clear(w.header)
}

func noContent(http.ResponseWriter, *http.Request) {}

func nativeRouting() http.Handler {
	mux := http.NewServeMux()
	for index := range routeCount {
		mux.HandleFunc(fmt.Sprintf("GET /route%03d", index), noContent)
	}
	mux.HandleFunc("GET /users/{id}", noContent)
	return mux
}

func httpxRouting() http.Handler {
	router := httpx.NewRouter(httpx.Config{})
	for index := range routeCount {
		router.Handle(http.MethodGet, fmt.Sprintf("/route%03d", index), http.HandlerFunc(noContent))
	}
	router.Handle(http.MethodGet, "/users/{id}", http.HandlerFunc(noContent)).Name("users.show")
	return router
}

func fuegoRouting(server *fuego.Server) http.Handler {
	for index := range routeCount {
		fuego.GetStd(server, fmt.Sprintf("/route%03d", index), noContent)
	}
	fuego.GetStd(server, "/users/{id}", noContent)
	return server.Mux
}

func adapterRouting() http.Handler {
	server := quietFuegoServer()
	router := httpx.NewRouter(httpx.Config{})
	for index := range routeCount {
		router.Handle(http.MethodGet, fmt.Sprintf("/route%03d", index), http.HandlerFunc(noContent))
	}
	router.Handle(http.MethodGet, "/users/{id}", http.HandlerFunc(noContent)).Name("users.show")
	fuegoadapter.Mount(server, "/api", router)
	return server.Mux
}

func nativeSerialization() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(benchPayload)
	})
	return mux
}

func httpxSerialization() http.Handler {
	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, benchUser]("/users/{id}", func(context.Context, struct{}) (benchUser, error) {
		return benchPayload, nil
	}).Name("users.show")
	return router
}

func fuegoSerialization(server *fuego.Server) http.Handler {
	fuego.Get(server, "/users/{id}", func(fuego.ContextNoBody) (benchUser, error) {
		return benchPayload, nil
	})
	return server.Mux
}

// quietFuegoServer disables Fuego's default logging middleware so routing and
// serialization are measured without a logger in the path.
func quietFuegoServer() *fuego.Server {
	return fuego.NewServer(
		fuego.WithoutLogger(),
		fuego.WithLoggingMiddleware(fuego.LoggingConfig{DisableRequest: true, DisableResponse: true}),
	)
}

// defaultFuegoServer keeps Fuego's default logging middleware, with its output
// discarded, to measure the stack a caller gets without tuning it.
func defaultFuegoServer() *fuego.Server {
	return fuego.NewServer(fuego.WithoutLogger())
}
