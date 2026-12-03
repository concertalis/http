// Package httpx is the Concertalis web layer: typed routes on net/http,
// composable middleware, RFC 9457 problem responses and route descriptors.
//
// The package clause is httpx, not http, so a consumer imports this package
// beside net/http with no alias. See ADR 0002 in the documentation repository
// and docs/adr/0001-public-contract.md here.
//
// The module is a library. It has no command, starts no server and performs no
// I/O of its own; the caller supplies the http.Handler and the http.Server.
package httpx
