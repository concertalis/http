# ADR 0001: The HTTP public contract

- **Status:** Accepted
- **Date:** 2026-12-02
- **Deciders:** Phillarmonic Software
- **Scope:** the v0.1.0 public API of `github.com/concertalis/http`
- **Sources:** ecosystem specification §2 and §4; governance ADR 0002
  (package names)

## Context

The specification gives `http` one job: "Typed routes, middleware, responses,
OpenAPI integration", on a "native `net/http`" baseline. It also fixes the
constraints that make the job hard:

- Typed input and output contracts must describe path, query, header and body
  sources.
- Wire DTOs, domain entities and response models stay separate.
- Route names are unique and stable, and a build must detect ambiguous patterns
  and invalid bindings.
- JSON, HTML, redirects, file and stream responses, multipart uploads and SSE
  are explicit response types, not a single untyped writer.
- Middleware ordering and route security are inspectable.
- Every route descriptor carries method, pattern, handler symbol, DTO
  references, content types, status and error schemas, auth requirements, rate
  policy and source ranges.
- Failures are RFC 9457 problem details with stable error codes, and no stack
  trace or internal detail reaches a production response.
- Deadlines, cancellation, trusted proxy settings, CORS and upload limits are
  explicit.

Two failure modes matter for the contract:

- **The framework in a library.** The package quietly grows a server, a DI
  container, a template engine and an ORM, and stops being usable from a
  three-file service that already has its own wiring. The specification forbids
  that: every component works without the distribution, an LLM, MCP, a network
  connection or telemetry.
- **The untyped escape hatch.** `map[string]any` and a stringly-typed handler
  become the path of least resistance, and the route descriptor becomes a
  fiction that no analyzer can trust. Typed routes have to be the easy path.

The specification also contains a proposed route expression:

```go
router.Post[CreateUserRequest, UserResponse]("/users", controller.Create).
    Name("users.create").RequirePermission("users.write").Status(201)
```

At the time of writing it is marked "proposed, not compiled". Go 1.27's generic
methods make it compilable as written, and this ADR keeps that shape.

This ADR decides what v0.1.0 publishes, the semantics the sketch does not show,
and the rule a future addition has to pass. It is the contract the tests in the
root package hold.

## Decision

### 1. One root package, named `httpx`

The module publishes a single root package containing routing, middleware,
responses, problems and route descriptors. The subpackages that later arrive
(`adapters/fuego`, test helpers) are separate packages or separate modules; none
of them changes a signature here.

The package clause is **`httpx`**, not `http`, following governance ADR 0002.
The module path stays `github.com/concertalis/http`. A consumer writes:

```go
import (
    "net/http"

    "github.com/concertalis/http"
)

func serve(router *httpx.Router) http.Handler { return router }
```

with no alias, which is the whole point of the decision. Checked against the
installed toolchain:

```console
$ go version
go version go1.27.4 darwin/arm64
$ go list std | grep -Ex 'httpx'
$ echo $?
1
```

The grep matches nothing, so the identifier never shadows a standard-library
package.

### 2. The boundary

`httpx` owns the transport edge and nothing beyond it:

- route registration, matching and middleware composition over `net/http`;
- decoding a typed input value from the documented request sources;
- encoding a typed output value or an explicit response type;
- RFC 9457 problem construction and writing;
- the static description of every registered route.

It does not own authentication or authorization (security), OpenAPI document
generation (openapi), template rendering (libretto), persistence, configuration
or lifecycle. Those layers use `httpx`; `httpx` does not reach into them.

### 3. API sketch for v0.1.0

Every exported identifier of v0.1.0 appears below. The routing and binding
waves implement it with the same signatures, and the tests in the root package
are the check that the sketch compiles.

```go
package httpx

import (
    "context"
    "errors"
    "io"
    "net/http"
    "time"

    "github.com/concertalis/validator"
)

// --- Configuration -------------------------------------------------------

type Config struct {
    TrustedProxies []string
    CORS           CORSPolicy
    MaxBodyBytes   int64
    MaxUploadBytes int64
    RequestTimeout time.Duration
}

type CORSPolicy struct {
    AllowedOrigins   []string
    AllowedMethods   []string
    AllowedHeaders   []string
    AllowCredentials bool
    MaxAge           time.Duration
}

// --- Routing -------------------------------------------------------------

type Router struct {
    // unexported fields
}

func NewRouter(cfg Config) *Router

func (r *Router) Use(specs ...MiddlewareSpec)

func (r *Router) Get[In, Out any](pattern string, h Handler[In, Out]) *Route
func (r *Router) Post[In, Out any](pattern string, h Handler[In, Out]) *Route
func (r *Router) Put[In, Out any](pattern string, h Handler[In, Out]) *Route
func (r *Router) Patch[In, Out any](pattern string, h Handler[In, Out]) *Route
func (r *Router) Delete[In, Out any](pattern string, h Handler[In, Out]) *Route

func (r *Router) Handle(method, pattern string, h http.Handler) *Route

func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request)
func (r *Router) Descriptors() []RouteDescriptor
func (r *Router) Validate() error

type Handler[In, Out any] func(ctx context.Context, in In) (Out, error)

type Middleware func(http.Handler) http.Handler

type MiddlewareSpec struct {
    Middleware Middleware
    Name       string
}

// --- Route builder -------------------------------------------------------

type Route struct {
    // unexported fields
}

func (r *Route) Name(name string) *Route
func (r *Route) HandlerSymbol(symbol string) *Route
func (r *Route) Status(code int) *Route
func (r *Route) MaxBodyBytes(n int64) *Route
func (r *Route) RequirePermission(permission string) *Route
func (r *Route) RatePolicy(policy string) *Route
func (r *Route) Use(specs ...MiddlewareSpec) *Route
func (r *Route) Origin(source SourceRange) *Route
func (r *Route) ValidateWith[In any](validate func(in In, bindings Bindings) validator.Violations) *Route
func (r *Route) Descriptor() RouteDescriptor

// --- Responses -----------------------------------------------------------

type Response interface {
    StatusCode() int
    Header() http.Header
    WriteTo(ctx context.Context, w http.ResponseWriter) error
}

type JSONResponse struct {
    Body    any
    Headers http.Header
    Status  int
}

func JSON(status int, body any) *JSONResponse
func (r *JSONResponse) StatusCode() int
func (r *JSONResponse) Header() http.Header
func (r *JSONResponse) WriteTo(ctx context.Context, w http.ResponseWriter) error

type HTMLResponse struct {
    Headers http.Header
    Body    []byte
    Status  int
}

func HTML(status int, body []byte) *HTMLResponse
func (r *HTMLResponse) StatusCode() int
func (r *HTMLResponse) Header() http.Header
func (r *HTMLResponse) WriteTo(ctx context.Context, w http.ResponseWriter) error

type RedirectResponse struct {
    Location string
    Status   int
}

func Redirect(status int, location string) *RedirectResponse
func (r *RedirectResponse) StatusCode() int
func (r *RedirectResponse) Header() http.Header
func (r *RedirectResponse) WriteTo(ctx context.Context, w http.ResponseWriter) error

type StreamResponse struct {
    Body        io.Reader
    Headers     http.Header
    ContentType string
    Status      int
}

func Stream(status int, contentType string, body io.Reader) *StreamResponse
func (r *StreamResponse) StatusCode() int
func (r *StreamResponse) Header() http.Header
func (r *StreamResponse) WriteTo(ctx context.Context, w http.ResponseWriter) error

type Event struct {
    ID   string
    Name string
    Data []byte
}

type SSEResponse struct {
    Events <-chan Event
}

func SSE(events <-chan Event) *SSEResponse
func (r *SSEResponse) StatusCode() int
func (r *SSEResponse) Header() http.Header
func (r *SSEResponse) WriteTo(ctx context.Context, w http.ResponseWriter) error

type NoContentResponse struct{}

func NoContent() *NoContentResponse
func (r *NoContentResponse) StatusCode() int
func (r *NoContentResponse) Header() http.Header
func (r *NoContentResponse) WriteTo(ctx context.Context, w http.ResponseWriter) error

type Upload struct {
    Open        func() (io.ReadCloser, error)
    Field       string
    FileName    string
    ContentType string
    Size        int64
}

// --- Problem details -----------------------------------------------------

type FieldProblem struct {
    Field   string
    Message string
    Code    string
    Detail  string
}

type Problem struct {
    Type     string
    Title    string
    Detail   string
    Instance string
    Code     string
    Errors   []FieldProblem
    Status   int
}

func NewProblem(status int, code, title string) *Problem
func (p *Problem) Error() string
func (p *Problem) WithDetail(detail string) *Problem
func (p *Problem) WithFieldProblems(problems ...FieldProblem) *Problem
func (p *Problem) StatusCode() int
func (p *Problem) Header() http.Header
func (p *Problem) WriteTo(ctx context.Context, w http.ResponseWriter) error

// --- Binding sources -----------------------------------------------------

type Source uint8

const (
    SourcePath Source = iota + 1
    SourceQuery
    SourceHeader
    SourceBody
    SourceMultipart
)

func (s Source) String() string

// --- Binding results -----------------------------------------------------

type Presence uint8

const (
    PresenceAbsent Presence = iota + 1
    PresenceNull
    PresencePresent
)

func (p Presence) String() string

type Bindings struct {
    // unexported fields
}

func (b Bindings) Presence(field string) Presence

// --- Route descriptors ---------------------------------------------------

type SourceRange struct {
    File        string
    StartLine   uint32
    StartColumn uint32
    EndLine     uint32
    EndColumn   uint32
}

type RequestDescriptor struct {
    DTO          string
    Sources      []Source
    ContentTypes []string
}

type ResponseDescriptor struct {
    DTO          string
    ErrorSchema  string
    Statuses     []int
    ContentTypes []string
}

type RouteDescriptor struct {
    Response      ResponseDescriptor
    Name          string
    Method        string
    Pattern       string
    Handler       string
    RatePolicy    string
    Request       RequestDescriptor
    Permissions   []string
    Middleware    []string
    Source        SourceRange
    SchemaVersion uint32
}

// --- Build errors --------------------------------------------------------

var ErrInvalidRoute = errors.New("httpx: invalid route")

type RouteError struct {
    Method  string
    Pattern string
    Problem string
}

func (e *RouteError) Error() string
func (e *RouteError) Unwrap() error

var ErrInvalidConfig = errors.New("httpx: invalid configuration")

type ConfigError struct {
    Field   string
    Value   string
    Problem string
}

func (e *ConfigError) Error() string
func (e *ConfigError) Unwrap() error
```

### 4. Semantics the sketch does not carry

**Configuration.** `Config` is passed once to `NewRouter`. `MaxBodyBytes` bounds reads on matched typed and raw routes, with `Route.MaxBodyBytes` available for per-route overrides. Zero selects the library's 1 MiB default, a positive value sets the byte limit, and a negative value disables it. `MaxUploadBytes` is reserved for multipart binding. Zero `RequestTimeout` adds no deadline. With no trusted proxy CIDRs, forwarded headers are ignored; with no allowed CORS origins, no CORS headers are sent.

The configured middleware wraps the named chain, in the order deadline, trusted
proxy, CORS, global specs, route specs, handler:

- The `RequestTimeout` deadline covers the whole request, including every
  named middleware, and cancels the handler context. The transport writes no
  timeout response of its own; a handler that observes the cancellation decides
  what to return.
- Each `TrustedProxies` entry must be a CIDR prefix. `Validate` reports malformed entries as configuration errors. Forwarded headers are consulted only from a listed immediate peer. Read `X-Forwarded-For` from right to left across header lines and take the first untrusted IP as `RemoteAddr`. If every hop is trusted, take the leftmost one. A malformed hop ends the search, and the last hop before it counts. For the scheme, use the rightmost `X-Forwarded-Proto` value if it is `http` or `https`. Ignore `X-Forwarded-Host`: many proxies pass a value from the client through. The nearest trusted proxy must append or overwrite its own scheme, and must append or overwrite the peer address it observed.
- An origin is allowed by exact match or by an explicit `*` without credentials. `Validate` reports wildcard origins with credentials as a configuration error, and such a policy writes no CORS headers. A preflight request receives 204 only when the policy allows its origin, method and requested headers. Otherwise it falls through to the mux. `Vary: Origin` is written when an enabled policy sees `Origin`; `MaxAge` is rendered in seconds.

Configuration-driven middleware has no per-route name, so it is not listed in
`RouteDescriptor.Middleware`; the descriptor lists the printable named specs it
wraps, global names first and route names second.

**Registration.** `Get`, `Post`, `Put`, `Patch` and `Delete` are generic methods
whose type arguments fix the input and output DTOs. `Handle` is the raw escape
hatch for an `http.Handler` that already knows what it is doing; it registers the
same descriptor fields but leaves the typed request and response references
empty. A route starts unnamed, and `Validate` rejects more than one route with
the same name, an empty or malformed pattern, a `nil` handler, and a pattern the
router's matcher cannot build. `Route.Name` is the only way a descriptor becomes
stable enough for another component to reference, so an unnamed route is legal
but discouraged.

**Matching.** Patterns use the Go 1.22 `net/http` syntax:
`"GET /users/{id}"`, with `{name}` segments and a trailing `{path...}`. Matching
is delegated to `http.ServeMux`, so the semantics are the standard library's,
not a new dialect. A pattern that makes the mux panic is caught during
registration and recorded as a `RouteError`, so construction never panics on
input.

**Binding.** A typed input struct declares its sources with field tags:
`path:"id"`, `query:"page"`, `header:"If-Match"`, `json:"..."`. A field with no
source tag participates in the JSON body, which is the default. `Source` names
the five sources, and `RequestDescriptor.Sources` records the set a DTO
actually uses, in the fixed order path, query, header, body, multipart. A field
of type `Upload` (or `[]Upload`) marks a multipart endpoint and sets
`SourceMultipart`.

The binder uses `encoding/json/v2` with v1 value conventions, exact member names by default, unknown-member rejection and duplicate-member rejection. A struct body decodes through a projection of its body fields, so JSON cannot fill path, query or header fields. Nested custom unmarshalers and explicit field options such as `case:ignore` can define their own matching semantics. Non-empty bodies require `application/json` or a `+json` media type and at most one JSON value. Problems list up to 20 top-level unknown names and note when more exist; a nested unknown name gets its full path. Raw handlers receive a `*http.MaxBytesError` if they read past the limit.

Path, query and header values support strings, bools, integers, floats, `time.Duration`, `time.Time` and slices of those types. Malformed queries and values produce 400 problems. An absent field keeps its zero value. Multipart decoding is reserved: routes with `Upload` describe `SourceMultipart` but cannot bind uploads.

The binding seam keeps the three facts `validator` needs in `Bindings`: for
every field it observed, the source name (a tag value, or the JSON name of a
body field) maps to `PresenceAbsent`, `PresenceNull` or `PresencePresent`. The
Go zero value is `PresencePresent` when the source supplied it, never
`PresenceAbsent`. `Route.ValidateWith` installs the application's validation
step over the decoded value and its bindings; the function builds
`validator.Constraint` values and chooses `validator.Present`, `Absent` or
`Null` from the binding, so validation sees the same three facts. Every
returned `validator.Violation` maps to one `FieldProblem`: `Path` to `Field`,
`Rule` to `Code`, the message key to `Message` and the rule text to `Detail`. A
validation failure is a 422 `VALIDATION_FAILED` problem that lists every
failing path in one response. Rule detail is copied verbatim and may include the rejected value. `Validate` rejects binding names shared by different sources, path fields missing from the current route's pattern (even when its DTO is shared), unsupported transport field types, explicit status codes outside 100 to 599 and mismatched `ValidateWith` input types. A mismatched validator produces a 500 if reached at runtime.

**Responses.** A typed handler returns `(Out, error)`. If `Out` implements
`Response`, that value is written as-is and controls status, headers and body.
Otherwise `Out` is JSON-encoded as `application/json` with status 200, or the
status set by `Route.Status`. The explicit response types cover every case the
specification names: `JSON` for a non-generic body, `HTML` for bytes produced by
a renderer the caller owns, `Redirect` for 3xx, `Stream` for a file or an
unbounded reader, `SSE` for a `text/event-stream` channel, and `NoContent` for
204. A stream is never pretended to be an ordinary JSON DTO. `Upload` is the
input counterpart for multipart; it exposes a file name, content type, size and
an `Open` function the handler calls exactly once.

**Middleware.** Configure `Router.Use` and `Route.Use` before the first request. The router builds the global chain once and each route builds its own chain once. Global middleware wraps the mux; route middleware wraps its route. Descriptors list the names in execution order. `Validate` reports unnamed specs as route errors.

**Problems.** `Problem` is both an RFC 9457 body and a Go `error`. `NewProblem` sets the type (`about:blank` by default), title, status and stable code. `WithDetail`, `WithFieldProblems` and `WithCause` return independent copies. `WriteTo` writes `application/problem+json`, and `Error` renders only the code and title. A handler can return a `Problem` as its value or error.

**Descriptors.** `Descriptors` returns a copy sorted by name, then method, so
two runs over the same registrations produce the same bytes. Every descriptor
carries `SchemaVersion: 1`. `Request.DTO` and `Response.DTO` are the Go type
names of the typed parameters, recorded with `reflect.TypeFor` at registration;
descriptor building does not decode or invoke anything, and this use is
documented here as the exception the rules require. The binder also reflects
over a DTO's fields to read its source tags and set the value a source
supplied; it never invokes a handler, a rule or a query. `Response.ErrorSchema`
is `"application/problem+json"`. `Source` is zero until a caller supplies source
ranges from generated descriptors; `Route.Origin` is how such a caller attaches
one, and a zero `SourceRange` is legal and means "not statically located", never
"verified".

### 5. Error model

Registration records problems instead of panicking on invalid configuration. `Router.Validate` returns joined errors; route problems match `ErrInvalidRoute` and configuration problems match `ErrInvalidConfig`. This check does not verify runtime handler behavior.

A handler returns `error`. The transport writes a problem response in exactly
four cases:

1. The error is, or wraps, a `*Problem`: that problem is written unchanged.
2. Binding failed: a 400 `INVALID_REQUEST` with field entries, a 413 `REQUEST_ENTITY_TOO_LARGE` when the route body limit is exceeded, a 415 `UNSUPPORTED_MEDIA_TYPE` for a missing or unsupported JSON media type, or a 501 `NOT_IMPLEMENTED` for unsupported multipart binding.
3. The route's `ValidateWith` step reports `validator.Violations`: a 422
   problem with code `VALIDATION_FAILED` and one field entry per violation, so
   every failing path is listed in one response.
4. Anything else: a 500 problem with code `INTERNAL_ERROR` and a fixed title and
   detail. The original error is not written into the body and is not formatted
   with `%v` into `Detail`; an injected logger is the caller's business, and no
   stack trace is ever serialized.

The status in a `*Problem` is authoritative for that response; the route's
declared status only applies to a successful typed value. Domain errors stay in
the domain: `httpx` does not invent an error taxonomy for another component's
rules, and a domain error is mapped to a `Problem` by the handler or by an
adapter that knows the domain.

The mux retains its standard plain-text 404 and 405. Once the final response starts, a failed write is reported as `ErrResponseInterrupted` and the router panics with `http.ErrAbortHandler` so `net/http` aborts the response. Recovery middleware must let this sentinel pass through. Informational responses other than 101 do not commit the final response.

### 6. Allowed ecosystem dependencies

Matching the specification §2 row for `http`:

| Component | Allowed direct ecosystem dependencies |
|---|---|
| `http` | `contracts`, `validator` |

The root package imports `github.com/concertalis/validator` in its binding
adapter, the one ecosystem import v0.1.0 needs; nothing else in the root package
imports an ecosystem module. The v0.1.0 `go.mod` requires `validator v0.1.0`,
and until that version is published a `replace` points at `../validator`; the
replace is removed before the first tag and is not part of the released module.
The adapter converts validator findings into `FieldProblem` values at the
request boundary and will convert contracts diagnostics into problem entries at
the same seam. Concretely: a validator `Violation` maps by copying its `Path`
into `FieldProblem.Field`, its `Rule` into `FieldProblem.Code`, its message key
into `FieldProblem.Message` and its rule text into `FieldProblem.Detail`; a
validator field with no value maps to a `FieldProblem` whose code records
whether the field was absent or null. A contracts `Diagnostic` will map by
copying its `Code` into `FieldProblem.Code` and its `Symbol` into
`FieldProblem.Field`, with the severity deciding whether the problem is 4xx or
5xx. No validator type is re-published as part of this module's data model:
`Route.ValidateWith` is the single exported signature that names
`validator.Violations`, because its argument is the value validator produced.
The validator ADR's binding contract, which expects the transport to supply
presence, is satisfied by `Bindings` at the same seam.

Nothing else may be imported: adding a third ecosystem import, a web framework,
a router, a template engine, a database driver or the distribution fails review.
`Fuego` stays an optional adapter in a separate module; it is not a runtime
requirement and is never imported by the root package.

### 7. Descriptor node kinds exported to the intelligence graph

`httpx` exports exactly one node kind and four edge kinds, and it does so
through `RouteDescriptor`, not by importing `intelligence`.

- **Node:** `route`, with the stable qualified ID
  `<module>/route/<name>` and `SchemaVersion: 1`. The descriptor's fields are
  the node's properties: method, pattern, handler symbol, request and response
  DTO references, content types, statuses, error schema, permissions, rate
  policy and source range.
- **Edges:** `handles` from the route to its handler symbol, `accepts` from the
  route to its request DTO, `returns` from the route to its response DTO, and
  `authorizes` from the route to each declared permission. A route with no
  declared permission produces no `authorizes` edge and is exactly the
  "explicit route security" violation §12.2 asks CI to report.

Node kinds `symbol`, `type`, `dto`, `handler`, `permission` and `validator` are
owned by the Go extractor, `contracts`, `security` and `validator`; this
component references them but mints none of them. Descriptor-derived edges are recorded with confidence
`declared`, never `verified static` and never `observed runtime`, because a
registration is a claim until an analyzer proves the handler and DTO resolve.
This package never presents a descriptor as a proof of runtime behavior.

### 8. Milestone and compatibility

v0.1.0 lands in M2 with the typed-route, middleware, problem and descriptor
surface above. The first tagged release publishes exactly these identifiers. A
following minor version may add identifiers, fields and builder methods; a
removal, a signature change or a changed meaning for an existing field is a
major version and needs a new ADR. The Fuego adapter prototype is a consumer of
`Handle` and `ServeHTTP`; if it cannot be implemented without changing these
signatures, this ADR is revised before the first tag rather than after it.

## Non-goals

- **A server or a CLI.** `httpx` exposes `ServeHTTP`; the caller owns
  `http.Server`, listening, TLS, signals and shutdown. There is no `cmd/`.
- **Authorization.** `RequirePermission` records a requirement for inspection
  and for the security layer to enforce; it does not decide anything. A route
  with no permission is visible as such, not silently public.
- **OpenAPI generation.** `RouteDescriptor` is the input; producing a document
  belongs to `openapi`, which may import `http` without a cycle.
- **Template rendering.** `HTML` takes finished bytes. Rendering belongs to
  `libretto` or to the caller.
- **Database access and business validation.** Binding is structural. A handler
  or an application service validates and persists.
- **Reflection-based binding of arbitrary values.** v0.1.0 uses struct tags and
  `encoding/json`; a custom decoder is an explicit adapter, not a magic
  fallback.
- **A global router or service locator.** Every router is constructed
  explicitly.
- **A framework adapter in the root module.** Fuego, and any future adapter,
  lives behind a separate module.

## Consequences

The root module is no longer a leaf: `go list -m all` reports `validator` beside
this module, which is the approved M2 dependency and the one the binding adapter
needs. Adding `contracts` later is then still a visible architectural event
rather than a quiet import, and the seam that consumes it is already named.

The generic methods make the intended call site read exactly like the
specification's example, at the cost of requiring Go 1.27. That is the declared
minimum anyway. A consumer that needs a raw handler uses `Handle`; a consumer
that wants a typed route pays nothing in ceremony.

The compile probe duplicated the sketch and implemented just enough behavior to
prove the signatures: net/http delegation, JSON binding, the response writers,
the problem writer and the descriptor copy. The routing wave landed the real
package and its tests, so the probe is deleted as this ADR required. The
middleware wave landed the deadline, trusted-proxy and CORS semantics above;
full multipart binding is still out of scope and the binding wave records that
gap as a 501 rather than claiming it.

## Amendments

- **Request binding and response lifecycle (Status: Accepted).** Supersedes the affected rules in sections 4 and 5 and the earlier error-reporting and body-limit amendments. The request decoder uses `encoding/json/v2`; response encoding stays on `encoding/json` for wire compatibility. Middleware is constructed once, proxy headers follow the trust boundary, raw bodies are limited, and binding and status errors are checked by `Validate`. The context-aware `Response.WriteTo` lets SSE stop on cancellation and flush headers and every event through `http.ResponseController`. SSE renders one `data:` field per CR, LF or CRLF-delimited line and rejects line breaks in names and IDs, plus NUL in IDs, before writing that event. A `Stream` closes its `io.Closer` body on every exit from `WriteTo`. Explicit responses append `Set-Cookie`, deduplicate `Vary` case-insensitively and replace other headers. Typed nil problems and responses become 500s. Explicit built-in response descriptors record known default statuses; application-defined responses can declare a status with `Route.Status`. `typeName` remains open: migration to full import paths would change published DTO identifiers and needs a separate decision.

- **2026-12-02 — middleware wave.** Added `ErrInvalidConfig` and `ConfigError`,
  because an invalid `TrustedProxies` CIDR is a configuration problem rather
  than a route problem and `NewRouter` cannot return an error. Specified the
  CORS preflight, origin-matching, `Vary`, forwarded-header and deadline
  semantics implemented in `cors.go`, `proxy.go` and `middleware.go`. Stated
  that configuration-driven middleware wraps the named chain without appearing
  in `RouteDescriptor.Middleware`, which lists the printable named specs.

- **2026-12-02 — release wave.** Added the `descriptor` package, and with it
  `contracts` to the module graph. §7's "exactly one node kind" describes the
  root package's `RouteDescriptor`; the module now also projects the `DTO` kind
  intelligence owns, because the `accepts` and `returns` edges §7 declares need
  a node to attach to. `descriptor.FromRoutes` emits one `route` node per named
  registration and one `DTO` node per distinct request or response DTO
  reference, each with a contracts qualified ID, schema version 1, a source
  span and `declared` evidence. It mints no `handler`, `permission`, `symbol` or
  `type` node, and it does not itself mint edges: the extractor derives them
  from the same route descriptor. A route with no name has no stable identifier
  and is rejected rather than given an invented one. A DTO node's span is the
  registration that declares the reference, not the type's declaration, and a
  zero span still means "not statically located". The root package's
  dependency table and import boundary are unchanged; `contracts` is imported
  only by `descriptor`.

- **2026-12-03 — node ID grammar.** `descriptor.Descriptor.ID` is a `string`
  rendered as `<kind-prefix>:<subject>` (`route:users.create`, `dto:userResponse`)
  instead of a `contracts.QualifiedID`, and `descriptor.Namespace` is gone. A
  qualified ID restricts both parts to a lowercase identifier alphabet, so the
  projection had to case-fold a route name and fold a DTO type name into that
  alphabet. Two routes named `routes.same` and `Routes.Same` were then rejected
  as a duplicate ID when the graph had no duplicate, and a DTO node's ID no
  longer spelled the type it named. The grammar, and why a `QualifiedID` cannot
  carry the subject, is fixed in container ADR 0003 §4; container is the first
  producer whose subject is a Go type name. `Validate` now also requires the ID
  prefix to name the descriptor's kind, so the two fields cannot disagree.

- **2026-12-22 — request body limit.** Corrected the claim that a zero
  `MaxBodyBytes` lets `net/http` apply its own limit: `net/http` applies no
  limit of its own to a handler that reads the request body. `MaxBodyBytes` now
  defaults to `DefaultMaxBodyBytes` (1 MiB) when zero. A positive value is the
  limit as before, and a negative value disables the limit explicitly;
  `Validate` accepts all three because they are all meaningful configuration.
  An over-limit body still answers 413 with code `REQUEST_ENTITY_TOO_LARGE`.
  `MaxUploadBytes` is reserved for multipart binding, which is not implemented
  in this release, so it has no effect yet. Applications that accept request
  bodies over 1 MiB must set `MaxBodyBytes`. Build applications with Go 1.27.5
  or later because of GO-2026-7038.

- **2026-12-22 — compatibility before v1.0.0.** §8 reserves a removal, a
  signature change or a changed meaning for a major version. That holds from
  v1.0.0 on. Until then a minor version may make such a change, and the changelog
  and an ADR record it. v0.2.0 is the first: it removes `descriptor.Namespace`,
  changes the type of `descriptor.Descriptor.ID` and limits request bodies by
  default.

- **2026-12-22 — route graph export.** Supersedes the node/edge ownership
  sentence of §7: the module now emits `handler` and `permission` nodes as well
  as `route` and `DTO`, because every edge needs a node at both ends.
  `descriptor.GraphFromRoutes` returns a `Graph` with
  `schema_version`, `nodes` and `edges`, and `Graph.JSON` renders that
  deterministic object; `FromRoutes` remains the node-only projection.
  `GraphFromRoutes` emits `handles`, `accepts`, `returns` and
  `authorizes` edges, all `declared`, with evidence that names the route and
  the registration file and line when `Origin` set them. Handler, permission
  and DTO nodes carry an empty source in the graph because only the route is
  registered at that location; the `route` node keeps its source, and
  `FromRoutes` keeps the DTO source spans. Pointer and slice markers are
  ignored for DTO identity so `User`, `*User`, `[]User` and `[]*User` are one
  node named without the marker.
- **2026-12-22 — handler names and permissions.** `RouteDescriptor.Handler` is
  filled by default from the registered function's runtime name normalized to
  `import/path.Func` or `import/path.Receiver.Method` (generic arguments,
  closures and method-value `-fm` suffixes are removed or rejected);
  `HandlerSymbol` always wins, even when called later. Anonymous functions
  stay empty. In package `main` the name stays `main.Func` and does not match
  an analyzed symbol; `HandlerSymbol` records the analyzable one. A raw
  `http.Handler` other than `http.HandlerFunc` is recorded as
  `import/path.Type.ServeHTTP`, without type arguments. The handler is never
  called. An empty
  permission or one with surrounding whitespace is refused by `Validate` and by
  `GraphFromRoutes`. `RequirePermission` still only records a requirement and
  enforces nothing.
- **2026-12-22 — producer rule for route edges.** Whoever writes a route's
  `handles` edge must also write its `authorizes` edges. `intelligence` relies
  on this when it treats a route with a `handles` edge and no `authorizes` edge
  as a declared security violation.
- **2026-12-24 — error reporting, response encoding and binding helpers (Status: Accepted).**
  Added `Config.OnError func(ctx context.Context, route RouteInfo, err error)`
  and `RouteInfo{Name, Method, Pattern string}`. `OnError` receives the error
  behind every typed-route response with status 500 or higher (a 5xx
  `*Problem`, a wrapped handler error, the nil-handler error, a JSON encoding
  failure and a failed response write) and never runs for a 4xx. The error is
  passed exactly as the handler returned it, so `errors.Is` and
  `errors.AsType` work. It may be called by many requests at once, and
  `RouteInfo` omits the request path because that can contain personal data.
  An explicit `Response` returned as a success value with a 5xx status also
  reaches `OnError`, with the response itself when it is an error and a status
  error otherwise.
  `Problem.WithCause(err)` attaches a cause reachable through
  `Problem.Unwrap`; the cause is never rendered by JSON, `Error()`, a header or
  `fmt` (including `%+v` and `%#v`). Success outputs and `JSONResponse` encode
  before the status is sent, so an encoding failure becomes the normal 500 and
  reaches `OnError`. A failed `Response.WriteTo` is reported to `OnError` and
  becomes a 500 only when nothing has been written yet; a failure after the
  status started, such as a client disconnect, reports the error without a
  second response. `FieldOf[T](bindings, name, value)` maps `Presence` to a
  `validator.Field[T]`. Non-struct typed inputs (maps, slices including slices
  of structs, and `json.RawMessage`) are described with `SourceBody` and
  `application/json`, matching what binding decodes; `struct{}` still has no
  sources and no content type. The module now requires `validator v0.2.0`.
  Andy accepted this
  amendment on 2026-12-24.
- **2026-12-24 — error-reporting repairs (Status: Accepted).** Corrects the
  previous 2026-12-24 amendment. `Config.OnError` still receives the errors
  behind 5xx responses, and also receives failed response writes. A failure
  before the response started becomes the normal 500; a failure after it
  started is reported wrapped in the exported `ErrResponseInterrupted`,
  including for a 4xx or success response, with the original write error and
  any 5xx problem still reachable through `errors.Is` and `errors.AsType`. This
  replaces the sentence saying `OnError` never runs for a 4xx. Responses for
  1xx, 204 and 304 (typed outputs, `JSONResponse`, `HTMLResponse`,
  `StreamResponse` and `Problem`) write no body, so a successful 204 or 304 is
  not reported as an error. `Problem` formats `%v`, `%s`, `%q` and `%+v` as its
  code and title only, so `slog` does not log `Detail` or field problems;
  `%#v` uses a copy without the cause, and a `Problem` value never renders the
  cause either. The response tracker passed to a custom `Response` forwards
  `http.Hijacker` and `io.ReaderFrom`; a successful hijack, read-from or flush
  counts as the response starting, so a later failure cannot write a second
  response or turn a hijacked connection into a 500. The README example logs
  the cause separately through `Problem.Unwrap`. Andy accepted this
  amendment on 2026-12-24.
- **2026-12-24 — embedded structs in request binding (Status: Accepted).**
  Fields of an embedded struct without its own JSON name are treated as fields
  of the input for path, query, header and body sources. Names, conflicts,
  embedded pointers and unexported embedded types follow `encoding/json`:
  shallower fields dominate, JSON tags win ties at the same depth, ambiguous
  same-depth fields are dropped, and a field of an unexported embedded struct
  is included. An embedded struct with its own JSON name stays a normal nested
  object, and an embedded type with its own `UnmarshalJSON` or `UnmarshalText`
  stays one value and is not flattened. An embedded pointer is allocated only
  when the request contains one of its fields (including an explicit null for a
  body field); absent fields leave it nil, and an unexported embedded pointer
  or a type that embeds itself returns a problem rather than panicking.
  Promoted fields are included in `Bindings.Presence`, unknown-field errors and
  `RequestDescriptor.Sources`. `{"Address":{...}}` is no longer accepted for an
  embedded struct without a JSON name; its fields are sent at the top level as
  `encoding/json` does, and an embedded field needs a JSON name to remain a
  nested object. Andy accepted this
  amendment on 2026-12-24.

## Specification examples

The specification §4 route expression compiles against this sketch. The test
`TestSpecExampleServesCreated` mirrors it with local DTOs and a controller
method value:

```go
type CreateUserRequest struct {
    Name string `json:"name"`
}

type UserResponse struct {
    ID   string `json:"id"`
    Name string `json:"name"`
}

func (controller) Create(ctx context.Context, in CreateUserRequest) (UserResponse, error) {
    return UserResponse{ID: "1", Name: in.Name}, nil
}

router.Post[CreateUserRequest, UserResponse]("/users", controller.Create).
    Name("users.create").RequirePermission("users.write").Status(201)
```

One part of §4 does not translate literally and is amended here rather than in
the specification: the specification's `controller.Create` appears as a value
without a declared type. Go needs the method to have the exact
`Handler[CreateUserRequest, UserResponse]` signature, which the test declares.
No other §4 snippet exists to compile. If a later revision adds one, it is
compiled in a test or amended here in the same change.

## Validation

```console
$ test -s docs/adr/0001-public-contract.md
$ go vet ./...
$ go test -race ./...
$ xdrun ci
```

The first command is the plan's check that this record is not empty. The second
and third pass against the root package and its tests. `xdrun ci` runs the
whole gate, including the strict documentation build that this page joins.
