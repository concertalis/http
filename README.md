# HTTP

**Documentation:** <https://concertalis.github.io/http/> — guides, the public contract ADR and the API reference.

Typed routes on `net/http`, middleware, RFC 9457 problem responses and route
descriptors for the Concertalis ecosystem.

The package clause is `httpx`, not `http`, so a consumer imports it beside
`net/http` without an alias (see [ADR 0001](docs/adr/0001-public-contract.md)).

> **Status: v0.5.0.** The public surface is fixed by
> [the public contract ADR](docs/adr/0001-public-contract.md) and holds for the
> 0.5 series. Until v1.0.0, a minor version may remove or rename an identifier or
> change what an existing field means; the changelog and an ADR record each such
> change. From v1.0.0 on, that needs a major version. The routing stack stays on
> native `net/http` for the reasons recorded in
> [ADR 0002](docs/adr/0002-native-vs-fuego.md).

## Module

```text
github.com/concertalis/http
```

## Quick start

```go
package main

import (
	"context"
	"net/http"

	"github.com/concertalis/http"
)

type createUserRequest struct {
	Name string `json:"name"`
}

type userResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func main() {
	router := httpx.NewRouter(httpx.Config{})
	router.Post[createUserRequest, userResponse]("/users", func(_ context.Context, in createUserRequest) (userResponse, error) {
		return userResponse{ID: "1", Name: in.Name}, nil
	}).Name("users.create").RequirePermission("users.write").Status(http.StatusCreated)

	// The caller owns http.Server, listening, TLS, signals and shutdown.
	_ = &http.Server{Addr: ":8080", Handler: router}
}
```

Runnable versions of every primary entry point live in
[`example_test.go`](example_test.go) and run as part of `go test`.

## Error reporting

`Config.OnError` receives the error behind every typed-route response with
status 500 or higher, and every failed response write. It may be called
concurrently by many requests, so keep it safe for concurrent use. The error
arrives as the handler returned it, so `errors.Is` and `errors.AsType` work;
`RouteInfo` carries the route name, method and pattern and deliberately omits
the request path. An explicit `Response` returned as a success value with a 5xx
status also reaches `OnError`.

A write failure before the response has started becomes the normal 500. A write
failure after it has started, for example when the client leaves during a 4xx
problem, is reported even when the status is 4xx or a success status, wrapped
in `ErrResponseInterrupted` so an application can filter it with `errors.Is`.
The underlying write error and any 5xx problem the handler meant to report stay
reachable through `errors.Is` and `errors.AsType`.

`slog` uses `%+v`, so `Problem` renders only its code and title there; its
`Detail` and field problems stay out of logs. The cause is attached separately:

```go
router := httpx.NewRouter(httpx.Config{
	OnError: func(ctx context.Context, route httpx.RouteInfo, err error) {
		cause := errors.Unwrap(err)
		if problem, ok := errors.AsType[*httpx.Problem](err); ok {
			cause = problem.Unwrap()
		}
		if cause != nil {
			slog.ErrorContext(ctx, "request failed",
				"route", route.Name,
				"method", route.Method,
				"pattern", route.Pattern,
				"error", err,
				"cause", cause)
			return
		}
		slog.ErrorContext(ctx, "request failed",
			"route", route.Name,
			"method", route.Method,
			"pattern", route.Pattern,
			"error", err)
	},
})
```

`ExampleConfig_OnError` in [`example_test.go`](example_test.go) is the runnable
version.

`Problem.WithCause` returns a copy with a cause reachable through `errors.Is`, `errors.AsType` and `Problem.Unwrap`. The JSON body, `Error()`, headers and `fmt` formatting omit the cause. `WithDetail` and `WithFieldProblems` also return copies. JSON is encoded before the final status is sent, so a failed encode becomes a 500 and reaches `OnError`. Responses for 1xx, 204 and 304 send no body.

A custom `Response` implements `WriteTo(context.Context, http.ResponseWriter) error`. Its writer supports `http.Hijacker` and `io.ReaderFrom`; a flush also starts the final response. After the final response starts, the router reports a write failure and panics with `http.ErrAbortHandler` so `net/http` can end the response. Recovery middleware must let that sentinel panic through. SSE flushes headers and each event through `http.ResponseController`; wrappers should expose `Unwrap` or support flushing directly.

## What httpx does

- **Typed routes.** `Get`, `Post`, `Put`, `Patch`, `Delete` carry their input and
  output DTOs as type arguments; `Handle` is the raw escape hatch. Patterns use
  the Go 1.22 `http.ServeMux` syntax, and `Validate` reports registration
  problems instead of panicking.
- **Binding.** Path, query, header and JSON body fields come from their declared sources. A non-empty typed body requires `application/json` or a `+json` media type. JSON names are case-sensitive by default; duplicate names, unknown struct members and trailing data are rejected. Nested types with custom decoding or explicit matching options control their own field matching. The problem lists up to 20 unknown top-level names. `Bindings` records absent, null or present, including for promoted embedded fields. `FieldOf(bindings, name, value)` combines that presence with the decoded value for `validator`. Validation can copy a rule's detail into the response, so avoid including sensitive values in it.
- **Responses.** A typed output is JSON-encoded, or an explicit `JSON`, `HTML`,
  `Redirect`, `Stream`, `SSE` or `NoContent` value controls the wire response.
  JSON is encoded before the status is sent, so an unencodable value becomes a
  500 rather than a success with a partial body. Responses for 1xx, 204 and 304
  send no body.
- **Problems.** Typed route failures use `application/problem+json` with stable codes. The mux still writes its standard plain-text 404 and 405 responses. Raw handlers control their own error format.
- **Middleware.** Call `Router.Use` and `Route.Use` before serving. Named middleware is built once per chain. Trusted proxies use the first untrusted address from the right of `X-Forwarded-For`; the nearest trusted proxy must append or overwrite its own `X-Forwarded-Proto`. `X-Forwarded-Host` is not used. Credentialed CORS requires explicit origins.
- **Descriptors.** `Router.Descriptors` describes every route, including the
  handler name filled in from the registered function by default. An explicit
  `HandlerSymbol` always wins. The `descriptor` package projects routes into
  intelligence nodes and `GraphFromRoutes` adds `handler` and `permission`
  nodes with `handles`, `accepts`, `returns` and `authorizes` edges, all
  `declared`. Handler, permission and DTO nodes have an empty source; the route
  keeps its registration span. Non-struct typed inputs such as maps, slices and
  `json.RawMessage` are described with the body source and
  `application/json`; `struct{}` still has no sources.

### Embedded structs

An embedded struct without a JSON name contributes its fields to the input for
every source, so shared paging settings tagged with `query`, `path` or `header`
are filled from those request parts and JSON fields are flattened. Names,
conflicts, embedded pointers and unexported embedded types follow
`encoding/json`. An embedded struct with its own JSON name (`json:"address"`)
stays a normal nested object, and an embedded type with its own `UnmarshalJSON`
or `UnmarshalText` stays one value rather than being flattened. An embedded
pointer is allocated only when the request contains one of its fields; absent
fields leave it nil, and an unexported embedded pointer or a self-embedding type
returns a normal problem instead of panicking. Promoted fields appear in
`Bindings.Presence`, unknown-field handling and the descriptor's sources.

An embedded struct without a JSON name is no longer accepted as a nested
`{"Address":{...}}` object; send its fields at the top level, as
`encoding/json` does. Give the embedded field a JSON name to keep a nested
object.

### Known limitations

Multipart binding is described but not decoded in 0.5.0: a request to a route
that declares `Upload` answers 501 `NOT_IMPLEMENTED`. `RequirePermission`
records a requirement for inspection and enforces nothing; `security` enforces
it. An empty permission or one with surrounding whitespace is a registration
error.

The default handler name comes from the runtime function name. An anonymous
function has no stable name and stays empty. In package `main` the runtime name
is `main.Func` rather than the import path, so call `HandlerSymbol` to record a
symbol an analyzer can resolve. Middleware and the rate policy stay out of the
graph. OpenAPI generation, template rendering and persistence are other
components' work.

## Body limit and Go version

`Config.MaxBodyBytes` applies to typed and raw routes; use `Route.MaxBodyBytes` to override it for one route. Zero selects `DefaultMaxBodyBytes` (1 MiB), a positive value sets the limit, and a negative value disables it. Typed requests over the limit get a 413 problem. Raw handlers must handle `*http.MaxBytesError` from reading the body.

Build applications with Go 1.27.5 or later. Go 1.27.0 to 1.27.4 is affected by
GO-2026-7038, where a crafted JSON body makes `encoding/json` build a very
large number of error values; the body limit bounds the cost.

## Place in the ecosystem

| | |
|---|---|
| Layer | web |
| Umbrella milestone | M2 |
| Ecosystem dependencies | `contracts`, `validator` |
| Optional adapters | Fuego is an unpublished evidence module under `adapters/fuego` |
| Used by | `forms`, `openapi` |

Every Concertalis component works without the framework distribution, an LLM,
MCP, a network connection or telemetry.

## Development

```bash
xdrun --list
xdrun ci
```

`xdrun ci` runs formatting, static analysis, linting, tests, security and
vulnerability checks, and the strict documentation build. `go test -race ./...`
runs the unit tests, the runnable examples and the `conformance` checks.

Adapters can run the same contract checks against their own handler with the
[`conformance`](conformance/conformance.go) package.

## License

BSD-3-Clause. See [LICENSE](LICENSE).

---

Part of the Concertalis ecosystem. A Phillarmonic Software project.
