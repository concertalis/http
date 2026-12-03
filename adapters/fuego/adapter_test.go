package fuegoadapter_test

import (
	"context"
	"net/http"
	"net/http/httptest"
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
