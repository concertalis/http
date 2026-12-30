# Glossary

The vocabulary this site uses for the web layer, as the
[public contract ADR](adr/0001-public-contract.md) defines it.

## Router

The value a consumer registers routes on, holding the configuration, the named middleware chain and every route it serves.

## Route descriptor

A stable, sorted description of one registered route that another component reads instead of guessing what the router serves.

## Binding

The record of which request source supplied each field and whether it was absent, null or present, so validation sees the same three facts.

## Problem document

An RFC 9457 body written as `application/problem+json` that is also a Go error carrying a stable code.

## Middleware

A `func(http.Handler) http.Handler` wrapper with a printable name, applied globally around the mux or around one route.

## Trusted proxy

A CIDR prefix identifying a trusted hop. The router uses forwarded headers only when the immediate peer is trusted. It scans `X-Forwarded-For` from the right and takes the rightmost scheme supplied by that proxy.

## DTO

The typed input or output struct a generic route method fixes at registration, whose Go type name the descriptor records.

## Route name

The stable identifier a route is given so its descriptor can be referenced by another component.

## Route graph

The `route`, `DTO`, `handler` and `permission` nodes for registered routes, joined by the declared `handles`, `accepts`, `returns` and `authorizes` edges.

## Handler symbol

The recorded name of a route's handler, filled from the registered function by default and overridden by `HandlerSymbol` when the runtime name is not analyzable, as in package `main`.
