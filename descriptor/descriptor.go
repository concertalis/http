// Package descriptor exports the intelligence nodes the HTTP component owns.
//
// A descriptor is a plain value projected from an httpx.RouteDescriptor. It
// carries the four fields specification §12.1 requires of every node — a stable
// qualified ID, a kind, a schema version and a source span — plus the evidence
// category that says how the claim was established. Projecting a descriptor runs
// no constructor, serves no request, reads no file and invokes no handler.
//
// The node kinds are the ones intelligence publishes for this layer: NodeRoute
// ("route") and NodeDTO ("DTO") in
// ../intelligence/docs/adr/0001-public-contract.md. They are referenced by name
// rather than imported, so this package does not depend on the graph library.
// Edges are not minted here: the extractor derives the handles, accepts, returns
// and authorizes edges from the same route descriptor, with the confidence
// category recorded in docs/adr/0001-public-contract.md §7.
package descriptor

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/concertalis/contracts"
	httpx "github.com/concertalis/http"
)

// SchemaVersion is the version of the descriptor vocabulary every descriptor
// carries. It is a value, not a pointer; treat it as read-only.
var SchemaVersion = contracts.SchemaVersion{Major: 1}

// Namespace is the identifier namespace this package mints descriptors under.
const Namespace = "http"

// Kind is an intelligence node kind.
type Kind string

// The node kinds this package emits. Their spellings are the ones
// intelligence.NodeRoute and intelligence.NodeDTO render, and both names appear
// in ../intelligence/docs/adr/0001-public-contract.md.
const (
	// KindRoute is a registered HTTP route. It matches intelligence's
	// NodeRoute ("route").
	KindRoute Kind = "route"
	// KindDTO is a request or response DTO referenced by a route. It matches
	// intelligence's NodeDTO ("DTO").
	KindDTO Kind = "DTO"
)

// Evidence is the confidence category of a descriptor, using the five names
// specification §12.1 fixes.
type Evidence string

// The confidence categories, in the order §12.1 lists them. A descriptor built
// from a registration is Declared: a registration is a claim until an analyzer
// proves the handler and DTO resolve.
const (
	EvidenceVerifiedStatic  Evidence = "verified static"
	EvidenceDeclared        Evidence = "declared"
	EvidenceObservedRuntime Evidence = "observed runtime"
	EvidenceInferred        Evidence = "inferred"
	EvidenceUnknown         Evidence = "unknown"
)

// Descriptor is one intelligence node projected from a route descriptor.
type Descriptor struct {
	ID            contracts.QualifiedID
	Kind          Kind
	Name          string
	Evidence      Evidence
	Source        contracts.SourceSpan
	SchemaVersion contracts.SchemaVersion
}

// FromRoutes projects route descriptors into intelligence nodes: one route node
// per named registration and one DTO node per distinct request or response DTO
// reference.
//
// The projection is deterministic. Routes are walked in name, method and pattern
// order, and the result is sorted by kind, then identifier, so two runs over the
// same registrations produce the same nodes in the same order. A DTO node takes
// the source span of the first registration that references it — that is where
// the reference is declared, not where the type is declared — and an empty
// anchor when the registration carries no source range. An anonymous empty
// struct is the conventional "no input" type and contributes no DTO node.
//
// A route with no name, or a name that cannot form an identifier, is an error:
// an unnamed route has no stable identifier for another component to reference.
// Two descriptors that would share an identifier are an error too, because a
// duplicate ID is a broken graph rather than a warning.
func FromRoutes(routes []httpx.RouteDescriptor) ([]Descriptor, error) {
	ordered := slices.Clone(routes)
	slices.SortFunc(ordered, compareRoutes)

	descriptors := make([]Descriptor, 0, len(ordered)*2)
	seen := make(map[string]struct{}, cap(descriptors))
	dtos := make(map[string]struct{}, len(ordered))

	routeID := func(name string) (contracts.QualifiedID, error) {
		id, err := contracts.NewQualifiedID(Namespace, "route."+strings.ToLower(name))
		if err != nil {
			return contracts.QualifiedID{}, fmt.Errorf("descriptor: route %q: %w", name, err)
		}
		return id, nil
	}

	for _, route := range ordered {
		if route.Name == "" {
			return nil, fmt.Errorf("descriptor: %s %s: route has no name", route.Method, route.Pattern)
		}
		id, err := routeID(route.Name)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seen[id.String()]; duplicate {
			return nil, fmt.Errorf("descriptor: duplicate id %q", id.String())
		}
		seen[id.String()] = struct{}{}
		span := spanFromRange(route.Source)

		descriptors = append(descriptors, Descriptor{
			SchemaVersion: SchemaVersion,
			ID:            id,
			Kind:          KindRoute,
			Name:          route.Name,
			Source:        span,
			Evidence:      EvidenceDeclared,
		})

		for _, dto := range []string{route.Request.DTO, route.Response.DTO} {
			if dto == "" || dto == "struct {}" {
				continue
			}
			if _, ok := dtos[dto]; ok {
				continue
			}
			dtoID, err := contracts.NewQualifiedID(Namespace, "dto."+identifier(nameWithoutPackage(dto)))
			if err != nil {
				return nil, fmt.Errorf("descriptor: dto %q: %w", dto, err)
			}
			if _, duplicate := seen[dtoID.String()]; duplicate {
				return nil, fmt.Errorf("descriptor: duplicate id %q", dtoID.String())
			}
			seen[dtoID.String()] = struct{}{}
			dtos[dto] = struct{}{}
			descriptors = append(descriptors, Descriptor{
				SchemaVersion: SchemaVersion,
				ID:            dtoID,
				Kind:          KindDTO,
				Name:          dto,
				Source:        span,
				Evidence:      EvidenceDeclared,
			})
		}
	}

	slices.SortFunc(descriptors, func(a, b Descriptor) int {
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		return a.ID.Compare(b.ID)
	})
	return descriptors, nil
}

// Validate checks that a descriptor carries every required field and that its
// kind and evidence are part of the vocabulary.
func (d Descriptor) Validate() error {
	if err := d.SchemaVersion.Validate(); err != nil {
		return fmt.Errorf("descriptor: schema_version: %w", err)
	}
	if d.SchemaVersion.Major != SchemaVersion.Major {
		return fmt.Errorf("descriptor: schema_version: %s is not %s", d.SchemaVersion, SchemaVersion)
	}
	if err := d.ID.Validate(); err != nil {
		return fmt.Errorf("descriptor: id: %w", err)
	}
	switch d.Kind {
	case KindRoute, KindDTO:
	default:
		return fmt.Errorf("descriptor: kind: unknown node kind %q", d.Kind)
	}
	if strings.TrimSpace(d.Name) == "" {
		return errors.New("descriptor: name: must not be empty")
	}
	if err := d.Source.Validate(); err != nil {
		return fmt.Errorf("descriptor: source: %w", err)
	}
	switch d.Evidence {
	case EvidenceVerifiedStatic, EvidenceDeclared, EvidenceObservedRuntime, EvidenceInferred, EvidenceUnknown:
	default:
		return fmt.Errorf("descriptor: evidence: unknown category %q", d.Evidence)
	}
	return nil
}

// compareRoutes orders routes by name, then method, then pattern, which is the
// order Router.Descriptors uses. No map is consulted, so the walk is stable.
func compareRoutes(a, b httpx.RouteDescriptor) int {
	if c := strings.Compare(a.Name, b.Name); c != 0 {
		return c
	}
	if c := strings.Compare(a.Method, b.Method); c != 0 {
		return c
	}
	return strings.Compare(a.Pattern, b.Pattern)
}

// spanFromRange adapts the http source range onto the contracts span.
func spanFromRange(source httpx.SourceRange) contracts.SourceSpan {
	return contracts.SourceSpan{
		File:        source.File,
		StartLine:   source.StartLine,
		StartColumn: source.StartColumn,
		EndLine:     source.EndLine,
		EndColumn:   source.EndColumn,
	}
}

// nameWithoutPackage drops a pointer or slice marker from a recorded Go type
// name so the identifier keeps the type, not the container. The recorded name
// itself stays in Descriptor.Name untouched.
func nameWithoutPackage(dto string) string {
	return strings.TrimLeft(dto, "*[]")
}

// identifier folds a Go type name into the qualified-identifier alphabet:
// lowercase letters, digits, dot, dash and underscore. Every run outside that
// alphabet becomes one dot, and leading or trailing separators are trimmed, so
// "*httpx.User" and "map[string]string" both project to a legal name.
func identifier(name string) string {
	var out strings.Builder
	pending := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			if pending && out.Len() > 0 {
				out.WriteByte('.')
			}
			pending = false
			out.WriteRune(r)
		default:
			pending = true
		}
	}
	return strings.Trim(out.String(), "._-")
}
