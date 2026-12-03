// Package fuegoadapter mounts a github.com/concertalis/http router on a Fuego
// server.
//
// It is a spike, not a dependency of the core module. The core module never
// imports Fuego: this package lives in its own module so a consumer that does
// not use Fuego pays nothing for it.
package fuegoadapter

import (
	"net/http"

	"github.com/concertalis/http"
	"github.com/go-fuego/fuego"
)

// Mount registers router on server under prefix. Fuego receives one standard
// http.Handler and httpx keeps ownership of matching and dispatch; no route is
// re-declared in Fuego and no handler is wrapped twice.
//
// The pattern is a subtree pattern, so every request under prefix reaches the
// router with the prefix stripped. A caller that needs Fuego's per-route
// OpenAPI registration should keep that route in Fuego instead, because this
// mount is deliberately one opaque handler.
func Mount(server *fuego.Server, prefix string, router *httpx.Router) *fuego.Route[any, any, any] {
	switch prefix {
	case "", "/":
		return fuego.Handle(server, "/", router)
	default:
		return fuego.Handle(server, prefix+"/", http.StripPrefix(prefix, router))
	}
}
