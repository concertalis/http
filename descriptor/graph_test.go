package descriptor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/concertalis/contracts"
	httpx "github.com/concertalis/http"
	"github.com/concertalis/http/descriptor"
)

// TestDTOMarkersShareOneNode covers the v0.2.0 duplicate-ID bug: User, *User,
// []User and []*User across several routes are one DTO, as request and as
// response, in either registration order.
func TestDTOMarkersShareOneNode(t *testing.T) {
	t.Parallel()

	build := func(order []string) []httpx.RouteDescriptor {
		router := httpx.NewRouter(httpx.Config{})
		for _, kind := range order {
			switch kind {
			case "user":
				router.Get[struct{}, userResponse]("/user", func(context.Context, struct{}) (userResponse, error) {
					return userResponse{}, nil
				}).Name("dto.user")
			case "pointer":
				router.Get[*userResponse, *userResponse]("/pointer", func(context.Context, *userResponse) (*userResponse, error) {
					return &userResponse{}, nil
				}).Name("dto.pointer")
			case "slice":
				router.Post[[]userResponse, []*userResponse]("/slice", func(context.Context, []userResponse) ([]*userResponse, error) {
					return []*userResponse{}, nil
				}).Name("dto.slice")
			case "slice-pointer":
				router.Put[[]*userResponse, []userResponse]("/slice-pointer", func(context.Context, []*userResponse) ([]userResponse, error) {
					return []userResponse{}, nil
				}).Name("dto.slice_pointer")
			}
		}
		if err := router.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		return router.Descriptors()
	}

	orders := [][]string{
		{"user", "pointer", "slice", "slice-pointer"},
		{"slice-pointer", "slice", "pointer", "user"},
	}
	var first []byte
	for _, order := range orders {
		nodes, err := descriptor.FromRoutes(build(order))
		if err != nil {
			t.Fatalf("FromRoutes(%v): %v", order, err)
		}
		var dtoNodes []descriptor.Descriptor
		routeNodes := 0
		for _, node := range nodes {
			switch node.Kind {
			case descriptor.KindDTO:
				dtoNodes = append(dtoNodes, node)
			case descriptor.KindRoute:
				routeNodes++
			}
		}
		if routeNodes != 4 {
			t.Fatalf("route nodes = %d, want 4", routeNodes)
		}
		if len(dtoNodes) != 1 {
			t.Fatalf("DTO nodes = %d (%+v), want 1 for marker variants of userResponse", len(dtoNodes), dtoNodes)
		}
		if got, want := dtoNodes[0].ID, "dto:descriptor_test.userResponse"; got != want {
			t.Errorf("DTO ID = %q, want %q", got, want)
		}
		if got, want := dtoNodes[0].Name, "descriptor_test.userResponse"; got != want {
			t.Errorf("DTO Name = %q, want the type without markers %q", got, want)
		}
		rendered, err := descriptor.JSON(nodes)
		if err != nil {
			t.Fatalf("JSON: %v", err)
		}
		if first == nil {
			first = rendered
		} else if !bytes.Equal(first, rendered) {
			t.Errorf("registration order changed the descriptor bytes\nfirst: %s\nagain: %s", first, rendered)
		}
	}
}

func TestGraphAcceptsNonStructJSONInputs(t *testing.T) {
	t.Parallel()

	router := httpx.NewRouter(httpx.Config{})
	router.Post[map[string]string, healthResponse]("/bulk", func(context.Context, map[string]string) (healthResponse, error) {
		return healthResponse{Status: "ok"}, nil
	}).Name("bulk.create").HandlerSymbol("controller.Bulk")
	router.Post[json.RawMessage, healthResponse]("/raw", func(context.Context, json.RawMessage) (healthResponse, error) {
		return healthResponse{Status: "ok"}, nil
	}).Name("raw.create").HandlerSymbol("controller.Raw")
	graph, err := descriptor.GraphFromRoutes(router.Descriptors())
	if err != nil {
		t.Fatalf("GraphFromRoutes: %v", err)
	}
	edges := map[string]bool{}
	for _, edge := range graph.Edges {
		if err := edge.Validate(); err != nil {
			t.Errorf("edge %+v: %v", edge, err)
		}
		edges[edge.From+" "+string(edge.Kind)+" "+edge.To] = true
	}
	for _, want := range []string{
		"route:bulk.create accepts dto:map[string]string",
		"route:raw.create accepts dto:jsontext.Value",
	} {
		if !edges[want] {
			t.Errorf("missing edge %q", want)
		}
	}
	for _, node := range graph.Nodes {
		if err := node.Validate(); err != nil {
			t.Errorf("node %s: %v", node.ID, err)
		}
	}
}

// TestGraphFromRoutesEmitsNodesAndEdges checks the projection of routes,
// handlers, DTOs and permissions into one graph with declared edges.
func TestGraphFromRoutesEmitsNodesAndEdges(t *testing.T) {
	t.Parallel()

	graph, err := descriptor.GraphFromRoutes(routes(t))
	if err != nil {
		t.Fatalf("GraphFromRoutes: %v", err)
	}
	if graph.SchemaVersion != descriptor.SchemaVersion {
		t.Errorf("SchemaVersion = %s, want %s", graph.SchemaVersion, descriptor.SchemaVersion)
	}

	nodes := make(map[string]descriptor.Descriptor, len(graph.Nodes))
	kinds := map[descriptor.Kind]int{}
	for _, node := range graph.Nodes {
		if err := node.Validate(); err != nil {
			t.Errorf("node %q: %v", node.ID, err)
		}
		nodes[node.ID] = node
		kinds[node.Kind]++
	}
	if kinds[descriptor.KindRoute] != 2 || kinds[descriptor.KindDTO] != 3 || kinds[descriptor.KindHandler] != 2 || kinds[descriptor.KindPermission] != 1 {
		t.Errorf("node kind counts = %v, want 2 routes, 3 DTOs, 2 handlers and 1 permission", kinds)
	}
	for _, id := range []string{"route:users.create", "route:health.get", "handler:controller.Create", "handler:controller.Health", "permission:users.write"} {
		if _, ok := nodes[id]; !ok {
			t.Errorf("missing node %q", id)
		}
	}
	if got := nodes["route:users.create"].Source.File; got != "internal/users/routes.go" {
		t.Errorf("route source file = %q, want the registration file", got)
	}
	if nodes["handler:controller.Create"].Source != (contracts.SourceSpan{}) {
		t.Errorf("handler node source = %+v, want empty", nodes["handler:controller.Create"].Source)
	}
	if nodes["permission:users.write"].Source != (contracts.SourceSpan{}) {
		t.Errorf("permission node source = %+v, want empty", nodes["permission:users.write"].Source)
	}
	for _, node := range graph.Nodes {
		if node.Kind == descriptor.KindDTO && node.Source != (contracts.SourceSpan{}) {
			t.Errorf("DTO node %q source = %+v, want empty in the graph", node.ID, node.Source)
		}
		if node.Evidence != descriptor.EvidenceDeclared {
			t.Errorf("node %q evidence = %q, want declared", node.ID, node.Evidence)
		}
	}

	edges := map[string]descriptor.Edge{}
	for _, edge := range graph.Edges {
		if edge.Confidence != descriptor.EvidenceDeclared {
			t.Errorf("edge %s -%s-> %s confidence = %q, want declared", edge.From, edge.Kind, edge.To, edge.Confidence)
		}
		if edge.Evidence == "" {
			t.Errorf("edge %s -%s-> %s has empty evidence", edge.From, edge.Kind, edge.To)
		}
		edges[edge.From+" "+string(edge.Kind)+" "+edge.To] = edge
	}
	wantEdges := []string{
		"route:users.create handles handler:controller.Create",
		"route:users.create accepts dto:descriptor_test.createUserRequest",
		"route:users.create returns dto:descriptor_test.userResponse",
		"route:users.create authorizes permission:users.write",
		"route:health.get handles handler:controller.Health",
		"route:health.get returns dto:descriptor_test.healthResponse",
	}
	if len(edges) != len(wantEdges) {
		t.Errorf("edge count = %d, want %d (%v)", len(edges), len(wantEdges), graph.Edges)
	}
	for _, key := range wantEdges {
		if _, ok := edges[key]; !ok {
			t.Errorf("missing edge %q", key)
		}
	}
	if got := edges["route:users.create handles handler:controller.Create"].Evidence; got != "internal/users/routes.go:12 registers users.create" {
		t.Errorf("handles evidence = %q, want the registration file, line and route", got)
	}
	if got := edges["route:users.create authorizes permission:users.write"].Evidence; got != "internal/users/routes.go:12 registers users.create" {
		t.Errorf("authorizes evidence = %q, want the registration file, line and route", got)
	}
}

// TestGraphSharesNodesAndDeduplicatesEdges checks that several routes share a
// handler, DTO or permission node without duplicate edges.
func TestGraphSharesNodesAndDeduplicatesEdges(t *testing.T) {
	t.Parallel()

	shared := "example.com/app.Handle"
	routes := []httpx.RouteDescriptor{
		{SchemaVersion: 1, Name: "one", Method: "GET", Pattern: "/one", Handler: shared, Response: httpx.ResponseDescriptor{DTO: "example.com/app.User"}, Permissions: []string{"users.read", "users.read"}},
		{SchemaVersion: 1, Name: "two", Method: "GET", Pattern: "/two", Handler: shared, Response: httpx.ResponseDescriptor{DTO: "[]*example.com/app.User"}, Permissions: []string{"users.read"}},
		{SchemaVersion: 1, Name: "three", Method: "GET", Pattern: "/three", Response: httpx.ResponseDescriptor{DTO: "*example.com/app.User"}},
	}
	graph, err := descriptor.GraphFromRoutes(routes)
	if err != nil {
		t.Fatalf("GraphFromRoutes: %v", err)
	}
	counts := map[descriptor.Kind]int{}
	for _, node := range graph.Nodes {
		counts[node.Kind]++
	}
	if counts[descriptor.KindRoute] != 3 || counts[descriptor.KindDTO] != 1 || counts[descriptor.KindHandler] != 1 || counts[descriptor.KindPermission] != 1 {
		t.Errorf("node counts = %v, want 3 routes, 1 DTO, 1 handler and 1 permission", counts)
	}
	seen := map[string]int{}
	for _, edge := range graph.Edges {
		key := edge.From + " " + string(edge.Kind) + " " + edge.To
		seen[key]++
	}
	want := []string{
		"route:one handles handler:" + shared,
		"route:one returns dto:example.com/app.User",
		"route:one authorizes permission:users.read",
		"route:two handles handler:" + shared,
		"route:two returns dto:example.com/app.User",
		"route:two authorizes permission:users.read",
		"route:three returns dto:example.com/app.User",
	}
	if len(seen) != len(want) {
		t.Errorf("edge count = %d, want %d (%v)", len(seen), len(want), graph.Edges)
	}
	for _, key := range want {
		if seen[key] != 1 {
			t.Errorf("edge %q count = %d, want 1", key, seen[key])
		}
	}
	for key, count := range seen {
		if count != 1 {
			t.Errorf("edge %q repeated %d times", key, count)
		}
	}
}

// TestGraphOmitsEmptyHandlerEdge keeps anonymous handlers out of the graph.
func TestGraphOmitsEmptyHandlerEdge(t *testing.T) {
	t.Parallel()

	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, healthResponse]("/health", func(context.Context, struct{}) (healthResponse, error) {
		return healthResponse{}, nil
	}).Name("health.get")
	graph, err := descriptor.GraphFromRoutes(router.Descriptors())
	if err != nil {
		t.Fatalf("GraphFromRoutes: %v", err)
	}
	for _, edge := range graph.Edges {
		if edge.Kind == descriptor.EdgeHandles {
			t.Errorf("anonymous route emitted handles edge %+v", edge)
		}
	}
	for _, node := range graph.Nodes {
		if node.Kind == descriptor.KindHandler {
			t.Errorf("anonymous route emitted handler node %+v", node)
		}
	}
}

// TestGraphFromRoutesRefusesBadPermissions makes the graph contract reject
// empty permissions and permissions with surrounding whitespace.
func TestGraphFromRoutesRefusesBadPermissions(t *testing.T) {
	t.Parallel()

	for name, permission := range map[string]string{
		"empty":          "",
		"only spaces":    "   ",
		"leading space":  " users.write",
		"trailing space": "users.write ",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			routes := []httpx.RouteDescriptor{{
				SchemaVersion: 1,
				Name:          "users.create",
				Method:        "POST",
				Pattern:       "/users",
				Permissions:   []string{permission},
			}}
			if _, err := descriptor.GraphFromRoutes(routes); err == nil {
				t.Fatalf("GraphFromRoutes accepted permission %q", permission)
			} else if !strings.Contains(err.Error(), "permission") {
				t.Errorf("error %q does not mention permission", err)
			}
		})
	}
}

// TestGraphJSONIsStableAndOrdered pins the object shape and byte stability.
func TestGraphJSONIsStableAndOrdered(t *testing.T) {
	t.Parallel()

	first, err := descriptor.GraphFromRoutes(routes(t))
	if err != nil {
		t.Fatalf("GraphFromRoutes: %v", err)
	}
	one, err := first.JSON()
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	again, err := first.JSON()
	if err != nil {
		t.Fatalf("JSON again: %v", err)
	}
	if !bytes.Equal(one, again) {
		t.Fatal("two renders of the same graph produced different bytes")
	}
	reversedRoutes := routes(t)
	for left, right := 0, len(reversedRoutes)-1; left < right; left, right = left+1, right-1 {
		reversedRoutes[left], reversedRoutes[right] = reversedRoutes[right], reversedRoutes[left]
	}
	reversed, err := descriptor.GraphFromRoutes(reversedRoutes)
	if err != nil {
		t.Fatalf("GraphFromRoutes reversed: %v", err)
	}
	other, err := reversed.JSON()
	if err != nil {
		t.Fatalf("JSON reversed: %v", err)
	}
	if !bytes.Equal(one, other) {
		t.Error("reversing the registration order changed the graph bytes")
	}
	text := string(one)
	if !strings.HasPrefix(text, "{\n  \"schema_version\": 1,\n  \"nodes\": [") {
		t.Errorf("graph JSON does not start with schema_version, nodes, edges: %s", text[:min(len(text), 120)])
	}
	if !strings.Contains(text, "\"confidence\": \"declared\"") || !strings.Contains(text, "\"evidence\":") {
		t.Errorf("graph JSON edges lack confidence or evidence: %s", text)
	}

	brokenEdges := append([]descriptor.Edge(nil), first.Edges...)
	brokenEdges = append(brokenEdges, descriptor.Edge{
		From: "route:users.create", Kind: descriptor.EdgeHandles, To: "handler:controller.Create", Confidence: descriptor.EvidenceDeclared, Evidence: "",
	})
	broken := first
	broken.Edges = brokenEdges
	if _, err := broken.JSON(); err == nil {
		t.Error("JSON accepted an edge with empty evidence")
	}
}

// TestGraphGolden pins the graph JSON bytes.
func TestGraphGolden(t *testing.T) {
	t.Parallel()

	graph, err := descriptor.GraphFromRoutes(routes(t))
	if err != nil {
		t.Fatalf("GraphFromRoutes: %v", err)
	}
	rendered, err := graph.JSON()
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	path := filepath.Join("testdata", "graph.json")
	if *update {
		if writeErr := os.WriteFile(path, append(rendered, '\n'), 0o644); writeErr != nil {
			t.Fatalf("write golden file: %v", writeErr)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file (run with -update to create it): %v", err)
	}
	if !bytes.Equal(rendered, bytes.TrimSuffix(want, []byte("\n"))) {
		t.Errorf("graph JSON drifted from %s\n--- got ---\n%s\n--- want ---\n%s", path, rendered, want)
	}
}
