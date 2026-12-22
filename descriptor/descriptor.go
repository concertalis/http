// Package descriptor exports the intelligence nodes the HTTP component owns.
//
// A descriptor is a plain value projected from an httpx.RouteDescriptor. It
// carries the four fields specification §12.1 requires of every node — a stable
// kind-prefixed ID, a kind, a schema version and a source span — plus the
// evidence category that says how the claim was established. Projecting a
// descriptor runs no constructor, serves no request, reads no file and invokes
// no handler.
//
// The node kinds are the ones intelligence publishes for this layer: NodeRoute
// ("route"), NodeDTO ("DTO"), NodeHandler ("handler") and NodePermission
// ("permission") in ../intelligence/docs/adr/0001-public-contract.md. They are
// referenced by name rather than imported, so this package does not depend on
// the graph library. FromRoutes emits route and DTO nodes; GraphFromRoutes emits
// those plus handler and permission nodes and the handles, accepts, returns and
// authorizes edges, all with the declared confidence category recorded in
// docs/adr/0001-public-contract.md §7.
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
	// KindHandler is the handler symbol a route registers. It matches
	// intelligence's NodeHandler ("handler").
	KindHandler Kind = "handler"
	// KindPermission is a declared permission a route requires. It matches
	// intelligence's NodePermission ("permission").
	KindPermission Kind = "permission"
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
	ID            string
	Kind          Kind
	Name          string
	Evidence      Evidence
	Source        contracts.SourceSpan
	SchemaVersion contracts.SchemaVersion
}

// FromRoutes projects route descriptors into intelligence nodes: one route node
// per named registration and one DTO node per distinct request or response DTO
// reference. Pointer and slice markers do not split a DTO: User, *User, []User
// and []*User are one node named by the type without the markers.
//
// The projection is deterministic. Routes are walked in name, method and pattern
// order, and the result is sorted by kind, then identifier, so two runs over the
// same registrations produce the same nodes in the same order. A DTO node takes
// the source span of the first registration that references it — that is where
// the reference is declared, not where the type is declared — and an empty
// anchor when the registration carries no source range. An anonymous empty
// struct is the conventional "no input" type and contributes no DTO node.
//
// A node ID is the node kind lowercased, a colon, then the subject verbatim:
// route:users.create, dto:userResponse. The subject is never case-folded, so two
// names that differ only in case stay two nodes. Container ADR 0003 §4 fixes the
// grammar. A route with no name, or a name with surrounding whitespace, is an
// error: an unnamed route has no stable identifier for another component to
// reference. Two descriptors that would share an identifier are an error too,
// because a duplicate ID is a broken graph rather than a warning.
func FromRoutes(routes []httpx.RouteDescriptor) ([]Descriptor, error) {
	ordered := slices.Clone(routes)
	slices.SortFunc(ordered, compareRoutes)

	descriptors := make([]Descriptor, 0, len(ordered)*2)
	seen := make(map[string]struct{}, cap(descriptors))
	dtos := make(map[string]struct{}, len(ordered))

	for _, route := range ordered {
		if route.Name == "" {
			return nil, fmt.Errorf("descriptor: %s %s: route has no name", route.Method, route.Pattern)
		}
		id, err := nodeID(KindRoute, route.Name)
		if err != nil {
			return nil, fmt.Errorf("descriptor: route %q: %w", route.Name, err)
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, fmt.Errorf("descriptor: duplicate id %q", id)
		}
		seen[id] = struct{}{}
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
			name := nameWithoutPackage(dto)
			if _, ok := dtos[name]; ok {
				continue
			}
			dtoID, err := nodeID(KindDTO, name)
			if err != nil {
				return nil, fmt.Errorf("descriptor: dto %q: %w", dto, err)
			}
			if _, duplicate := seen[dtoID]; duplicate {
				return nil, fmt.Errorf("descriptor: duplicate id %q", dtoID)
			}
			seen[dtoID] = struct{}{}
			dtos[name] = struct{}{}
			descriptors = append(descriptors, Descriptor{
				SchemaVersion: SchemaVersion,
				ID:            dtoID,
				Kind:          KindDTO,
				Name:          name,
				Source:        span,
				Evidence:      EvidenceDeclared,
			})
		}
	}

	slices.SortFunc(descriptors, compareDescriptors)
	return descriptors, nil
}

// Validate checks that a descriptor carries every required field, that its ID
// names its kind and that its kind and evidence are part of the vocabulary.
func (d Descriptor) Validate() error {
	if err := d.SchemaVersion.Validate(); err != nil {
		return fmt.Errorf("descriptor: schema_version: %w", err)
	}
	if d.SchemaVersion.Major != SchemaVersion.Major {
		return fmt.Errorf("descriptor: schema_version: %s is not %s", d.SchemaVersion, SchemaVersion)
	}
	switch d.Kind {
	case KindRoute, KindDTO, KindHandler, KindPermission:
	default:
		return fmt.Errorf("descriptor: kind: unknown node kind %q", d.Kind)
	}
	if err := validateID(d.ID, d.Kind); err != nil {
		return fmt.Errorf("descriptor: id: %w", err)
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

// nameWithoutPackage drops pointer and slice markers from a recorded Go type
// name, so User, *User, []User and []*User are one DTO node. The normalized name
// is what the node records in Name, whichever route comes first.
func nameWithoutPackage(dto string) string {
	return strings.TrimLeft(dto, "*[]")
}

// nodeID builds <kind-prefix>:<subject>. The subject is used verbatim, which is
// what keeps *app.UserService and app.UserService apart; a name with whitespace
// around it is refused because the graph cannot show the difference.
func nodeID(kind Kind, subject string) (string, error) {
	if subject == "" || subject != strings.TrimSpace(subject) {
		return "", errors.New("want a non-empty name without surrounding whitespace")
	}
	return kindPrefix(kind) + ":" + subject, nil
}

// kindPrefix is the node kind lowercased with spaces replaced by hyphens, so
// intelligence's "DTO" becomes "dto" and "config key" would become "config-key".
func kindPrefix(kind Kind) string {
	return strings.ReplaceAll(strings.ToLower(string(kind)), " ", "-")
}

// validateID checks that an ID names the kind the descriptor claims and carries
// a subject. Splitting at the first colon is the rule container ADR 0003 §4
// states; nothing after it is read as structure.
func validateID(id string, kind Kind) error {
	prefix, subject, ok := strings.Cut(id, ":")
	if !ok {
		return errors.New("want <kind>:<subject>")
	}
	if want := kindPrefix(kind); prefix != want {
		return fmt.Errorf("prefix %q is not %q for kind %q", prefix, want, kind)
	}
	if strings.TrimSpace(subject) == "" {
		return errors.New("want a subject after the kind prefix")
	}
	return nil
}
