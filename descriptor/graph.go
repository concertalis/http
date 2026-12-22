package descriptor

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/concertalis/contracts"
	httpx "github.com/concertalis/http"
)

// EdgeKind is an intelligence edge kind minted from route descriptors.
type EdgeKind string

// The edge kinds this package emits. Every one is declared from a route
// registration.
const (
	// EdgeHandles goes from a route to the handler symbol it registered.
	EdgeHandles EdgeKind = "handles"
	// EdgeAccepts goes from a route to its request DTO.
	EdgeAccepts EdgeKind = "accepts"
	// EdgeReturns goes from a route to its response DTO.
	EdgeReturns EdgeKind = "returns"
	// EdgeAuthorizes goes from a route to each declared permission.
	EdgeAuthorizes EdgeKind = "authorizes"
)

// Graph is the bounded descriptor export: nodes and the declared edges between
// them, in one deterministic document.
type Graph struct {
	Nodes         []Descriptor
	Edges         []Edge
	SchemaVersion contracts.SchemaVersion
}

// Edge is one declared relationship between two graph nodes.
type Edge struct {
	From       string
	Kind       EdgeKind
	To         string
	Confidence Evidence
	Evidence   string
}

// Validate checks that an edge names both endpoints, uses a known edge kind and
// confidence category, and carries evidence text.
func (e Edge) Validate() error {
	if strings.TrimSpace(e.From) == "" {
		return errors.New("descriptor: edge from: must not be empty")
	}
	switch e.Kind {
	case EdgeHandles, EdgeAccepts, EdgeReturns, EdgeAuthorizes:
	default:
		return fmt.Errorf("descriptor: edge kind: unknown kind %q", e.Kind)
	}
	if strings.TrimSpace(e.To) == "" {
		return errors.New("descriptor: edge to: must not be empty")
	}
	switch e.Confidence {
	case EvidenceVerifiedStatic, EvidenceDeclared, EvidenceObservedRuntime, EvidenceInferred, EvidenceUnknown:
	default:
		return fmt.Errorf("descriptor: edge confidence: unknown category %q", e.Confidence)
	}
	if strings.TrimSpace(e.Evidence) == "" {
		return errors.New("descriptor: edge evidence: must not be empty")
	}
	return nil
}

// GraphFromRoutes projects route descriptors into the graph: route, DTO,
// handler and permission nodes, plus the declared handles, accepts, returns and
// authorizes edges. Handler, permission and DTO nodes have an empty source
// because only the route's registration location is known.
func GraphFromRoutes(routes []httpx.RouteDescriptor) (Graph, error) {
	base, err := FromRoutes(routes)
	if err != nil {
		return Graph{}, err
	}
	nodes := make([]Descriptor, 0, len(base)*2)
	nodeSeen := make(map[string]struct{}, len(base)*2)
	for _, node := range base {
		if node.Kind == KindDTO {
			node.Source = contracts.SourceSpan{}
		}
		nodeSeen[node.ID] = struct{}{}
		nodes = append(nodes, node)
	}

	ordered := slices.Clone(routes)
	slices.SortFunc(ordered, compareRoutes)

	edges := make([]Edge, 0, len(ordered)*4)
	edgeSeen := make(map[string]struct{}, len(ordered)*4)
	addNode := func(node Descriptor) {
		if _, ok := nodeSeen[node.ID]; ok {
			return
		}
		nodeSeen[node.ID] = struct{}{}
		nodes = append(nodes, node)
	}
	addEdge := func(edge Edge) {
		key := edge.From + "\x00" + string(edge.Kind) + "\x00" + edge.To
		if _, ok := edgeSeen[key]; ok {
			return
		}
		edgeSeen[key] = struct{}{}
		edges = append(edges, edge)
	}

	for _, route := range ordered {
		routeID, idErr := nodeID(KindRoute, route.Name)
		if idErr != nil {
			return Graph{}, fmt.Errorf("descriptor: route %q: %w", route.Name, idErr)
		}
		evidence := routeEvidence(route)
		if route.Handler != "" {
			handlerID, handlerErr := nodeID(KindHandler, route.Handler)
			if handlerErr != nil {
				return Graph{}, fmt.Errorf("descriptor: route %q handler %q: %w", route.Name, route.Handler, handlerErr)
			}
			addNode(Descriptor{
				SchemaVersion: SchemaVersion,
				ID:            handlerID,
				Kind:          KindHandler,
				Name:          route.Handler,
				Evidence:      EvidenceDeclared,
			})
			addEdge(Edge{
				From:       routeID,
				Kind:       EdgeHandles,
				To:         handlerID,
				Confidence: EvidenceDeclared,
				Evidence:   evidence,
			})
		}
		if dto := route.Request.DTO; dto != "" && dto != "struct {}" {
			dtoID, dtoErr := nodeID(KindDTO, nameWithoutPackage(dto))
			if dtoErr != nil {
				return Graph{}, fmt.Errorf("descriptor: route %q request DTO %q: %w", route.Name, dto, dtoErr)
			}
			addEdge(Edge{
				From:       routeID,
				Kind:       EdgeAccepts,
				To:         dtoID,
				Confidence: EvidenceDeclared,
				Evidence:   evidence,
			})
		}
		if dto := route.Response.DTO; dto != "" && dto != "struct {}" {
			dtoID, dtoErr := nodeID(KindDTO, nameWithoutPackage(dto))
			if dtoErr != nil {
				return Graph{}, fmt.Errorf("descriptor: route %q response DTO %q: %w", route.Name, dto, dtoErr)
			}
			addEdge(Edge{
				From:       routeID,
				Kind:       EdgeReturns,
				To:         dtoID,
				Confidence: EvidenceDeclared,
				Evidence:   evidence,
			})
		}
		for _, permission := range route.Permissions {
			if permissionErr := validatePermission(permission); permissionErr != nil {
				return Graph{}, fmt.Errorf("descriptor: route %q: %w", route.Name, permissionErr)
			}
			permissionID, permissionIDErr := nodeID(KindPermission, permission)
			if permissionIDErr != nil {
				return Graph{}, fmt.Errorf("descriptor: route %q permission %q: %w", route.Name, permission, permissionIDErr)
			}
			addNode(Descriptor{
				SchemaVersion: SchemaVersion,
				ID:            permissionID,
				Kind:          KindPermission,
				Name:          permission,
				Evidence:      EvidenceDeclared,
			})
			addEdge(Edge{
				From:       routeID,
				Kind:       EdgeAuthorizes,
				To:         permissionID,
				Confidence: EvidenceDeclared,
				Evidence:   evidence,
			})
		}
	}

	slices.SortFunc(nodes, compareDescriptors)
	slices.SortFunc(edges, compareEdges)
	return Graph{SchemaVersion: SchemaVersion, Nodes: nodes, Edges: edges}, nil
}

func validatePermission(permission string) error {
	if strings.TrimSpace(permission) == "" {
		return errors.New("permission must not be empty")
	}
	if permission != strings.TrimSpace(permission) {
		return fmt.Errorf("permission %q must not have surrounding whitespace", permission)
	}
	return nil
}

func routeEvidence(route httpx.RouteDescriptor) string {
	location := route.Source.File
	if location != "" && route.Source.StartLine > 0 {
		location = fmt.Sprintf("%s:%d", location, route.Source.StartLine)
	}
	if location == "" {
		return "registers " + route.Name
	}
	return fmt.Sprintf("%s registers %s", location, route.Name)
}

func compareDescriptors(a, b Descriptor) int {
	if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

func compareEdges(a, b Edge) int {
	if c := strings.Compare(a.From, b.From); c != 0 {
		return c
	}
	if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
		return c
	}
	if c := strings.Compare(a.To, b.To); c != 0 {
		return c
	}
	return strings.Compare(a.Evidence, b.Evidence)
}
