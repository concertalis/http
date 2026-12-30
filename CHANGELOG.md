# Changelog

All notable changes to HTTP are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project adheres
to [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.5.0] - 2026-12-30

### Changed

- Typed request bodies require `Content-Type: application/json` or a `+json` media type when non-empty. The decoder matches JSON member names exactly by default and rejects duplicates and unknown struct members. JSON tags such as `json:"id,string"` now apply to requests. The response encoder is unchanged.
- Raw routes now get the same request body limit as typed routes. Use `Route.MaxBodyBytes` for exceptions. A raw handler receives `*http.MaxBytesError` when it reads past the limit and decides how to respond.
- `Response.WriteTo` takes a request context. `Stream` closes an `io.Closer` body, and SSE flushes headers and each event, stops on cancellation and safely frames multiline data. Failed writes after the final response starts report the error and abort the response.
- Middleware is built once. Explicit response headers append cookies, deduplicate `Vary` and replace other headers. `Problem.WithCause`, `WithDetail` and `WithFieldProblems` return independent copies.
- Trusted proxies use the nearest untrusted hop in `X-Forwarded-For` and the nearest proxy's scheme. `Validate` rejects wildcard CORS with credentials.

### Fixed

- `Validate` reports incompatible validator types, path tags absent from the route pattern, conflicting names across binding sources, unsupported transport field types, malformed `json` tags and invalid status codes. A mismatched validator also produces a 500 if the route is served without validation.
- Typed nil problems and responses become 500s. Early Hints leave the final status available. Explicit response descriptors use known status defaults rather than claiming 200 for a 204 or a redirect. Malformed queries return 400 instead of silently dropping parameters. Unknown top-level JSON names are listed up to 20 with an overflow notice.

### Upgrade notes

- Set the JSON media type and send exact, unique JSON names. Update custom responses and direct `WriteTo` calls to take a context. Recovery middleware must re-panic `http.ErrAbortHandler`. Capture the result of every `Problem.With...` call.
- Finish middleware configuration before serving. Set route limits for larger raw uploads and handle limit errors there. Give each binding source a distinct name, check `Validate` before serving, and use explicit CORS origins when credentials are enabled. Make sure your nearest trusted proxy overwrites or appends its own `X-Forwarded-Proto`. `Validate` also reports `json` tags that `encoding/json/v2` refuses, such as a space after the comma. Event streams need a writer that can flush, directly or through `Unwrap`; otherwise the response is aborted.

## [0.4.0] - 2026-12-24

### Added

- `Config.OnError` and `RouteInfo`: `OnError` receives the error behind every
  typed-route response with status 500 or higher, including a 5xx `*Problem`, a
  wrapped handler error, the nil-handler error and a failed JSON encoding. It is
  passed exactly as the handler returned it so `errors.Is` and `errors.AsType`
  work; it may be called by many requests at once, and `RouteInfo` omits the
  request path. An explicit `Response` with a 5xx status also reaches `OnError`.
- `ErrResponseInterrupted`: a write failure after the response started is
  reported to `OnError` wrapped in this error, with the original write error
  and any 5xx problem reachable through `errors.Is` and `errors.AsType`. This
  also applies to 4xx and success responses; a failure before the response
  started becomes the normal 500.
- `Problem.WithCause` and `Problem.Unwrap`: the cause is reachable by
  `errors.Is` and `errors.AsType` but never appears in JSON, `Error()`, a header
  or `fmt` formatting. `%+v` renders only the code and title, and `%#v` hides
  the cause.
- `FieldOf[T](bindings, name, value)` maps `Bindings.Presence` to a
  `validator.Field[T]`.

### Changed

- Success JSON outputs and `JSONResponse` now encode before sending the status,
  so a value JSON cannot encode becomes the normal 500 and reaches `OnError`
  instead of a success with a broken body. A failed `Response.WriteTo` is
  reported to `OnError`; after the response has started it is wrapped in
  `ErrResponseInterrupted` and does not write a second response.
- Responses for 1xx, 204 and 304 send no body, so a successful 204 or 304 is
  no longer reported to `OnError` as a body-not-allowed write error.
- `Problem` `%+v` shows only the code and title again, so `slog` does not log
  `Detail` or field problems.
- The response tracker passed to a custom `Response` forwards
  `http.Hijacker` and `io.ReaderFrom`; a successful hijack, read-from or flush
  counts as the response starting, so a later error cannot add a second
  response or turn a hijacked connection into a 500.
- Request binding now promotes fields of embedded structs for path, query,
  header and body sources following `encoding/json` rules for names, conflicts,
  embedded pointers and unexported embedded types. An embedded struct with its
  own JSON name remains a normal nested object, and an embedded type with its
  own `UnmarshalJSON` or `UnmarshalText` stays one value. Promoted fields are
  included in `Bindings.Presence`, unknown-field handling and the request
  descriptor sources, and an embedded pointer is allocated only when the
  request supplies one of its fields. `{"Address":{...}}` is no longer accepted
  for an embedded struct without a JSON name; send its fields at the top
  level.
- Non-struct typed inputs (maps, slices including slices of structs, and
  `json.RawMessage`) are now described with `SourceBody` and `application/json`
  to match how binding decodes them. `struct{}` still has no sources.
- The module requires `validator` v0.2.0.

## [0.3.0] - 2026-12-22

### Added

- `descriptor.Graph`, `descriptor.Edge`, `descriptor.EdgeKind`,
  `descriptor.KindHandler`, `descriptor.KindPermission`, `GraphFromRoutes` and
  `Graph.JSON`. The graph emits `route`, `DTO`, `handler` and `permission`
  nodes plus `handles`, `accepts`, `returns` and `authorizes` edges, all with
  `declared` confidence. Handler, permission and DTO nodes carry an empty
  source because only the route registration location is known; the route node
  keeps its source. `FromRoutes` keeps its node projection and DTO source
  spans.
- A checked `ExampleGraphFromRoutes` example.

### Changed

- `RouteDescriptor.Handler` is now filled in by default from the registered
  function, using its runtime name normalized to `import/path.Type.Method` or
  `import/path.Func`. An explicit `Route.HandlerSymbol` always wins, including
  when called later. Anonymous functions stay empty. In package `main` the
  runtime name is `main.Func`; `HandlerSymbol` records an analyzable symbol
  there. A raw `http.Handler` other than `http.HandlerFunc` is recorded as
  `import/path.Type.ServeHTTP`, without type arguments. The handler is never
  called.
- An empty permission or one with surrounding whitespace is now a registration
  error: `Router.Validate` reports a `RouteError` and `GraphFromRoutes`
  rejects it. `RequirePermission` still records a requirement and enforces
  nothing.

### Fixed

- `descriptor.FromRoutes` failed for the whole router with
  `duplicate id "dto:..."` when one route referenced `User` and another
  `[]User` (or `*User` or `[]*User`). Pointer and slice markers are now
  ignored for DTO identity, and the node's `Name` is the type without the
  markers, whichever route comes first. Two routes with the same route name are
  still an error.

## [0.2.0] - 2026-12-22

### Changed

- Request bodies now default to a 1 MiB limit (`DefaultMaxBodyBytes`) when
  `Config.MaxBodyBytes` is zero instead of being unbounded. A body over the
  limit answers 413 with code `REQUEST_ENTITY_TOO_LARGE`. Applications that
  accept request bodies larger than 1 MiB must now set `MaxBodyBytes`; a
  negative value disables the limit and has to be asked for explicitly.
- `descriptor.Descriptor.ID` is a kind-prefixed string (`route:users.create`,
  `dto:userResponse`) instead of a `contracts.QualifiedID`, and
  `descriptor.Namespace` is removed. The qualified identifier forced a route name
  and a DTO type name through a lowercase alphabet, which merged names differing
  only in case and reported a duplicate ID for routes that are not duplicates.
  `Validate` now also checks that the ID prefix names the descriptor's kind.

## [0.1.1] - 2026-12-03

### Fixed

- The module builds from the published `contracts` and `validator` modules
  instead of `replace` directives that pointed at checkouts beside this
  repository. A `replace` is resolved only in the main module, so the stand-ins
  were invisible to a consumer and fatal to CI: `go build` failed with
  "replacement directory ../contracts does not exist".

## [0.1.0] - 2026-12-02

### Added

- Typed routes over `net/http`: `NewRouter`, the generic `Get`, `Post`, `Put`,
  `Patch` and `Delete` methods, `Handle` for a handler that already knows what it
  is doing, and the `Route` builder (`Name`, `HandlerSymbol`, `Status`,
  `RequirePermission`, `RatePolicy`, `Use`, `Origin`, `ValidateWith`).
- Request binding from path, query, header and JSON body sources. Unknown fields
  and trailing data are rejected, `MaxBodyBytes` bounds the body, and `Bindings`
  tells absent, null and present apart for `validator`.
- Success responses as a typed value, or as an explicit `JSON`, `HTML`,
  `Redirect`, `Stream`, `SSE` or `NoContent` response, with the route's declared
  status applied to a successful typed value.
- RFC 9457 `Problem` values that are both a response and an error, with stable
  codes, field entries and no stack trace or internal error text in the body.
- Middleware as ordered, named specs at router and route scope, plus the
  configured request deadline, trusted-proxy handling and explicit CORS policy.
- Route descriptors from `Router.Descriptors`, sorted for byte-stable output and
  carrying method, pattern, handler symbol, request and response DTO references,
  content types, statuses, permissions, rate policy, middleware names and source
  ranges.
- The `descriptor` package, which projects route descriptors into intelligence
  `route` and `DTO` nodes. Every node carries a `contracts` qualified ID, schema
  version 1, a source span and a `declared` evidence category, and `JSON` output
  is byte-stable.
- Runnable examples for `NewRouter`, `Router.Post`, `Bindings`, `ValidateWith`
  and `Problem`, and the `conformance` package of reusable checks an adapter can
  run against its own handler.
- The Fuego comparison adapter in `adapters/fuego`, kept in a separate module as
  an evidence artifact for the native-versus-Fuego decision; it is not part of
  the released module and carries no version promise.
- Repository skeleton: README, LICENSE (BSD-3-Clause), AGENTS.md, SCAFFOLDING.md.

### Known limitations

- Multipart uploads are described (`Upload`, `SourceMultipart`) but not decoded
  in 0.1.0: a request to such a route answers 501 `NOT_IMPLEMENTED` rather than a
  silently zero `Upload`.
- `RequirePermission` records a requirement for inspection. Enforcement belongs
  to `security`.
- OpenAPI generation belongs to `openapi`, template rendering to the caller or
  `libretto`, and persistence to the application. `httpx` owns none of them.
