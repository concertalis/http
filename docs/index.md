# Typed HTTP routing for Go on net/http

`httpx` is the Concertalis web layer: typed routes, middleware, RFC 9457
problem responses and route descriptors over Go's `net/http`. It is for teams
building Concertalis services that want the standard library underneath without
stringly-typed handlers and responses.

> **Status: v0.1.0.** The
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
- **Problem responses.** RFC 9457 problem details built from the shared
  diagnostics vocabulary in `contracts`.
- **Route descriptors.** A description of what a router serves, which
  `intelligence` reads instead of guessing.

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

Every failure leaves by the same door: a binding error, a validation failure and a
handler error all become one `*Problem`, so a single writer produces the RFC 9457
body instead of three.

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
