package fuegoadapter_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/concertalis/http"
	fuegoadapter "github.com/concertalis/http/adapters/fuego"
	"github.com/go-fuego/fuego"
)

type mountIn struct {
	ID string `path:"id"`
}

type mountOut struct {
	ID string `json:"id"`
}

// TestMountServesHTTPXRouter proves the adapter is a real consumer of
// ServeHTTP: Fuego owns the server and the mount, httpx owns matching and the
// typed handler.
func TestMountServesHTTPXRouter(t *testing.T) {
	t.Parallel()

	server := fuego.NewServer(fuego.WithoutLogger())
	router := httpx.NewRouter(httpx.Config{})
	router.Get[mountIn, mountOut]("/users/{id}", func(_ context.Context, in mountIn) (mountOut, error) {
		return mountOut{ID: in.ID}, nil
	}).Name("users.show")

	fuegoadapter.Mount(server, "/api", router)

	req := httptest.NewRequest(http.MethodGet, "/api/users/42", nil)
	rec := httptest.NewRecorder()
	server.Mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/users/42 status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got, want := rec.Body.String(), `{"id":"42"}`+"\n"; got != want {
		t.Errorf("GET /api/users/42 body: got %q, want %q", got, want)
	}
}

type mountBodyIn struct {
	Name string `json:"name"`
}

type mountBodyOut struct {
	Name string `json:"name"`
}

// TestMountedRouterLimitsLargeBody proves mounted routes read request bodies
// through httpx binding, so the default body limit and 413 problem apply
// through Fuego's server without any Fuego body handling in the path.
func TestMountedRouterLimitsLargeBody(t *testing.T) {
	t.Parallel()

	server := fuego.NewServer(fuego.WithoutLogger())
	router := httpx.NewRouter(httpx.Config{})
	router.Post[mountBodyIn, mountBodyOut]("/users", func(_ context.Context, in mountBodyIn) (mountBodyOut, error) {
		return mountBodyOut(in), nil
	}).Name("users.create")
	fuegoadapter.Mount(server, "/api", router)

	bodyAt := func(size int) string {
		const prefix = `{"name":"`
		const suffix = `"}`
		return prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix
	}
	preview := func(body string) string {
		const limit = 160
		if len(body) <= limit {
			return body
		}
		return body[:limit] + "...(truncated)"
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/users", strings.NewReader(bodyAt(httpx.DefaultMaxBodyBytes)))
	req.Header.Set("Content-Type", "application/json")
	server.Mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/users at default limit status: got %d, want 200 (body %s)", rec.Code, preview(rec.Body.String()))
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/users", strings.NewReader(bodyAt(httpx.DefaultMaxBodyBytes+1)))
	req.Header.Set("Content-Type", "application/json")
	server.Mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("POST /api/users over default limit status: got %d, want 413 (body %s)", rec.Code, preview(rec.Body.String()))
	}
	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("over-limit response content type: got %q", got)
	}
	if !strings.Contains(rec.Body.String(), `"REQUEST_ENTITY_TOO_LARGE"`) {
		t.Errorf("over-limit response body: got %s, want REQUEST_ENTITY_TOO_LARGE problem", rec.Body.String())
	}
}
