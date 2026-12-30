# Typed HTTP routing for Go on net/http

`httpx` is the Concertalis web layer: typed routes, middleware, RFC 9457
problem responses and route descriptors over Go's `net/http`. It is for teams
building Concertalis services that want the standard library underneath without
stringly-typed handlers and responses.

> **Status: v0.5.0.** The
> [public contract ADR](adr/0001-public-contract.md) fixes the released surface,
> and the [native-versus-Fuego ADR](adr/0002-native-vs-fuego.md) records why the
> routing stack stays on `net/http`. The package README and the runnable
> examples in the source tree describe the API.

## What belongs here

`httpx` is the web layer: the small vocabulary a Concertalis component uses to
declare routes and answer requests with the standard library underneath.

- **Typed routes.** Path parameters and handlers that carry their types instead
  of stringly-typed maps.
- **Middleware.** Composable request and response wrappers, with no global
  registry and no hidden I/O.
- **Problem responses.** RFC 9457 problem details with stable codes and field errors. The `descriptor` package uses `contracts` for graph data.
- **Route descriptors.** A description of what a router serves, which
  `intelligence` reads instead of guessing: route, DTO, handler and permission
  nodes with `handles`, `accepts`, `returns` and `authorizes` edges from
  `descriptor.GraphFromRoutes`. Handler names are detected from the registered
  function by default; `HandlerSymbol` overrides them.

Anything that only one component consumes stays in that component. The core
module stays dependency-light; optional adapters live in separate modules under
`adapters/`.

```mermaid
flowchart LR
    request["request"] --> router["Router.ServeHTTP"]
    router --> binding["binding: path, query, header, body"]
    binding --> bindings["Bindings: Presence"]
    bindings --> validate["Route.ValidateWith"]
    validate --> handler["Handler(ctx, In)"]
    handler --> response["Response"]
    binding -->|"unparseable field"| problem["*Problem"]
    validate -->|"Violations"| problem
    handler -->|"error"| problem
    problem --> response
    response --> writer["net/http ResponseWriter"]
```

Binding, validation and handler errors on typed routes use the same RFC 9457 writer. The standard mux still handles unmatched paths and methods with plain-text 404 and 405 responses.

## Body limit and Go version

`Config.MaxBodyBytes` applies to typed and raw routes. `Route.MaxBodyBytes` overrides it for one route. Zero selects the 1 MiB default, a positive value is a byte limit, and a negative value disables the limit. Typed bodies require a JSON content type when non-empty. Raw handlers decide how to respond when reading the body returns `*http.MaxBytesError`.

Build applications with Go 1.27.5 or later. Go 1.27.0 to 1.27.4 is affected by
GO-2026-7038, where a crafted JSON body makes `encoding/json` build a very
large number of error values; the body limit bounds the cost.

## Module

```text
github.com/concertalis/http
```

The package clause is `httpx`, so a consumer imports the module without an
alias and still names the standard library `http`.

## Development

Use Drun as the project entrypoint:

```bash
xdrun --list
xdrun ci
```

The CI task checks formatting, static analysis, linting, tests, security,
vulnerabilities, and this documentation site.
