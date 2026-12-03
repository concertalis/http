# ADR 0002: Native `net/http` versus a Fuego adapter

- **Status:** Accepted
- **Date:** 2026-12-02
- **Deciders:** Phillarmonic Software
- **Scope:** the routing and serialization stack of `github.com/concertalis/http`
  v0.1.0
- **Sources:** ADR 0001 §1 and §8; ecosystem specification §4; spike
  `P_HTTP_V1_W03_T02`

## Context

Fuego (`github.com/go-fuego/fuego`) offers type-parameterized controllers,
dependency-light routing on `http.ServeMux`, and generated OpenAPI. It is the
closest Go framework to the shape ADR 0001 already publishes, so it is the one
worth measuring before the v0.1.0 route API is frozen.

The question is narrow: **should `httpx` route and serialize through Fuego, keep
its own implementation on `net/http`, or offer both?**

ADR 0001 §8 already constrains the answer. Any adapter has to be a consumer of
`httpx.Router.ServeHTTP` and must not change a signature. The spike therefore
lives in `adapters/fuego`, a separate module, and the core module must remain
Fuego-free. That boundary is a precondition, not a result.

## Method

The benchmark harness is `adapters/fuego/bench_test.go`. It measures two
independent costs:

- **Routing.** One parameterized route (`GET /users/{id}`) is registered beside
  100 sibling routes, and every case writes `204` with no body. The number
  covers matching and the framework's per-request wrapper, not binding or
  serialization.
- **Serialization.** The same four-field struct is returned by every case, and
  the request carries `Accept: application/json`. The number covers path
  matching, context construction, encoding and response writing.

Five cases are compared:

- `native`: `http.NewServeMux` with a plain `http.HandlerFunc`.
- `httpx`: the v0.1.0 router on the same mux.
- `fuego`: Fuego v0.21.0 with its default logging middleware explicitly
  disabled.
- `fuego-default`: Fuego v0.21.0 as `fuego.NewServer()` ships it, with log output
  discarded. `fuego.WithoutLogger()` alone silences `slog` but leaves the logging
  middleware installed, so the two cases are separated deliberately.
- `fuego-adapter`: `adapters/fuego.Mount` serving an `httpx.Router` under `/api`
  through `fuego.Handle`.

Environment and command:

```console
$ go version
go version go1.27.4 darwin/arm64
$ sysctl -n machdep.cpu.brand_string
Apple M4
$ cd adapters/fuego
$ go test -run '^$' -bench . -benchmem -count=5 ./...
```

Each row in the tables below is the median of the five runs; the raw output
follows.

### Routing

| Case | ns/op | B/op | allocs/op | Relative to native |
|---|---:|---:|---:|---:|
| `native` | 71.96 | 16 | 1 | 1.00x |
| `httpx` | 81.87 | 32 | 2 | 1.14x |
| `fuego` (logging off) | 72.63 | 16 | 1 | 1.01x |
| `fuego-default` | 1219 | 336 | 16 | 16.9x |
| `fuego-adapter` | 325.1 | 544 | 7 | 4.52x |

### Serialization

| Case | ns/op | B/op | allocs/op | Relative to native |
|---|---:|---:|---:|---:|
| `native` | 296.6 | 160 | 4 | 1.00x |
| `httpx` | 400.0 | 384 | 9 | 1.35x |
| `fuego` (logging off) | 1004 | 848 | 20 | 3.39x |
| `fuego-default` | 2385 | 1170 | 35 | 8.04x |

### Raw output

```text
goos: darwin
goarch: arm64
pkg: github.com/concertalis/http/adapters/fuego
cpu: Apple M4
BenchmarkRouting/native-10   	16431565	        71.70 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/native-10   	16622647	        73.17 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/native-10   	16018296	        72.42 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/native-10   	17157992	        71.96 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/native-10   	16711268	        71.50 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/httpx-10    	14906337	        79.38 ns/op	      32 B/op	       2 allocs/op
BenchmarkRouting/httpx-10    	14395191	        81.87 ns/op	      32 B/op	       2 allocs/op
BenchmarkRouting/httpx-10    	15191427	        78.55 ns/op	      32 B/op	       2 allocs/op
BenchmarkRouting/httpx-10    	15351639	        82.37 ns/op	      32 B/op	       2 allocs/op
BenchmarkRouting/httpx-10    	14469235	        86.19 ns/op	      32 B/op	       2 allocs/op
BenchmarkRouting/fuego-10    	16420380	        73.78 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/fuego-10    	15773060	        74.30 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/fuego-10    	16920384	        72.12 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/fuego-10    	16994227	        71.54 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/fuego-10    	16836246	        72.63 ns/op	      16 B/op	       1 allocs/op
BenchmarkRouting/fuego-default-10         	  979780	      1229 ns/op	     336 B/op	      16 allocs/op
BenchmarkRouting/fuego-default-10         	  998404	      1206 ns/op	     336 B/op	      16 allocs/op
BenchmarkRouting/fuego-default-10         	 1000000	      1211 ns/op	     336 B/op	      16 allocs/op
BenchmarkRouting/fuego-default-10         	 1000000	      1238 ns/op	     336 B/op	      16 allocs/op
BenchmarkRouting/fuego-default-10         	 1000000	      1219 ns/op	     336 B/op	      16 allocs/op
BenchmarkRouting/fuego-adapter-10         	 3752770	       320.6 ns/op	     544 B/op	       7 allocs/op
BenchmarkRouting/fuego-adapter-10         	 3750740	       326.6 ns/op	     544 B/op	       7 allocs/op
BenchmarkRouting/fuego-adapter-10         	 3730572	       328.4 ns/op	     544 B/op	       7 allocs/op
BenchmarkRouting/fuego-adapter-10         	 3701414	       322.2 ns/op	     544 B/op	       7 allocs/op
BenchmarkRouting/fuego-adapter-10         	 3723795	       325.1 ns/op	     544 B/op	       7 allocs/op
BenchmarkSerialization/native-10          	 4041733	       296.6 ns/op	     160 B/op	       4 allocs/op
BenchmarkSerialization/native-10          	 4059445	       299.9 ns/op	     160 B/op	       4 allocs/op
BenchmarkSerialization/native-10          	 3834866	       305.0 ns/op	     160 B/op	       4 allocs/op
BenchmarkSerialization/native-10          	 3925010	       296.2 ns/op	     160 B/op	       4 allocs/op
BenchmarkSerialization/native-10          	 4080920	       294.9 ns/op	     160 B/op	       4 allocs/op
BenchmarkSerialization/httpx-10           	 3116218	       384.4 ns/op	     384 B/op	       9 allocs/op
BenchmarkSerialization/httpx-10           	 2955865	       407.1 ns/op	     384 B/op	       9 allocs/op
BenchmarkSerialization/httpx-10           	 3024782	       397.0 ns/op	     384 B/op	       9 allocs/op
BenchmarkSerialization/httpx-10           	 2832034	       407.8 ns/op	     384 B/op	       9 allocs/op
BenchmarkSerialization/httpx-10           	 2881080	       400.0 ns/op	     384 B/op	       9 allocs/op
BenchmarkSerialization/fuego-10           	 1000000	      1014 ns/op	     848 B/op	      20 allocs/op
BenchmarkSerialization/fuego-10           	 1000000	      1004 ns/op	     848 B/op	      20 allocs/op
BenchmarkSerialization/fuego-10           	 1000000	      1014 ns/op	     848 B/op	      20 allocs/op
BenchmarkSerialization/fuego-10           	 1250252	       961.1 ns/op	     848 B/op	      20 allocs/op
BenchmarkSerialization/fuego-10           	 1252833	       964.4 ns/op	     848 B/op	      20 allocs/op
BenchmarkSerialization/fuego-default-10   	  492351	      2427 ns/op	    1170 B/op	      35 allocs/op
BenchmarkSerialization/fuego-default-10   	  514384	      2385 ns/op	    1170 B/op	      35 allocs/op
BenchmarkSerialization/fuego-default-10   	  505684	      2349 ns/op	    1170 B/op	      35 allocs/op
BenchmarkSerialization/fuego-default-10   	  489369	      2580 ns/op	    1170 B/op	      35 allocs/op
BenchmarkSerialization/fuego-default-10   	  518905	      2377 ns/op	    1170 B/op	      35 allocs/op
```

### Dependency weight

```console
$ go list -m all | wc -l          # core module
       2
$ go list -deps ./... | wc -l     # core module
     200
$ cd adapters/fuego
$ go list -m all | wc -l          # adapter module
      40
$ go list -deps ./... | wc -l     # adapter module
     263
```

The core module's two modules are itself and `validator`. The release wave added
`contracts` for the `descriptor` package, so the same command now reports three
modules (`http`, `contracts`, `validator`) and 212 packages; nothing else moved.
The adapter module
carries 40 modules, including `kin-openapi`, `go-playground/validator/v10`,
`gorilla/schema`, `golang-jwt/jwt/v5`, `google/uuid` and two YAML stacks.

## Decision

**Keep `httpx` on native `net/http` for v0.1.0. Do not adopt Fuego as the core
router or serializer, and do not publish `adapters/fuego` as a supported
integration in this release.**

The measurements support that in three parts:

- Routing is not the differentiator. With its logging middleware off, Fuego
  dispatches at native speed (72.63 against 71.96 ns/op) because it delegates to
  the same `http.ServeMux`. `httpx` pays 1.14x for its descriptor wrapper and one
  extra allocation per request. There is no routing performance reason to adopt
  Fuego.
- Serialization is the differentiator. Fuego's typed response path costs 1004
  ns/op and 20 allocations against `httpx` at 400.0 ns/op and 9 allocations, so
  `httpx` is 2.5x cheaper for the same payload. The default Fuego stack is
  8.04x the native cost. Adopting Fuego would move the hot path backwards.
- The dependency weight is disproportionate. Thirty-eight extra modules and a
  second OpenAPI generator would enter the module graph to duplicate work that
  `openapi` already does from `RouteDescriptor`, while ADR 0001 keeps the core
  dependency set to `validator` and `contracts`.

Fuego's default logging middleware is also a cost a caller inherits unless they
know to disable it: 1219 ns/op and 16 allocations for a route that does nothing.
That is defensible as a framework default, but it is not a cost this library
should impose on every consumer.

The adapter stays as an evidence artifact, in its own module, with no version
promise and no entry in the core `go.mod`. It demonstrates that ADR 0001 §8 is
satisfiable: `Mount` consumes `httpx.Router.ServeHTTP` and Fuego's `Handle`
without changing either signature. No ADR 0001 revision is needed on that point.

Revisit this decision only with a new ADR and new measurements. A credible case
would need Fuego's typed response path near `httpx` on both time and
allocations, and a resolution for the duplicated OpenAPI ownership.

## Consequences

- The core module imports neither Fuego nor any of its transitive modules.
  `go list -deps ./...` in the repository root contains no `fuego` entry.
- `httpx` keeps its own descriptor, binder and response writers. The 1.14x
  routing and 1.35x serialization premium over a bare mux buys typed input,
  middleware inspection, problem responses and descriptors, and that trade is
  accepted.
- `adapters/fuego` is outside the root module, so the root `./...` pattern does
  not compile or test it. Its checks have to be invoked explicitly, and a future
  CI addition must name the nested module or it will silently stop running.
- The benchmark harness is committed, so a later reviewer can rerun the same
  command and challenge the decision with fresh numbers.

## Validation

```console
$ go list -deps ./... | grep -i fuego   # must print nothing
$ xdrun ci                              # core module gate
$ cd adapters/fuego
$ go vet ./...
$ go test -race ./...
$ go test -run '^$' -bench . -benchmem -count=5 ./...
```
