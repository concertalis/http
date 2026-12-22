# Changelog

All notable changes to HTTP are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project adheres
to [Semantic Versioning](https://semver.org/).

## [Unreleased]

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
