package descriptor_test

import (
	"bytes"
	"context"
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/concertalis/contracts"
	httpx "github.com/concertalis/http"
	"github.com/concertalis/http/descriptor"
)

var update = flag.Bool("update", false, "rewrite the golden files under testdata")

// createUserRequest exercises every declared source, so the fixture proves the
// projection reads the DTO reference the binder recorded rather than one this
// test guessed.
type createUserRequest struct {
	ID      string `path:"id"`
	IfMatch string `header:"If-Match"`
	Name    string `json:"name"`
	Page    int    `query:"page"`
}

type userResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type healthResponse struct {
	Status string `json:"status"`
}

func routes(t *testing.T) []httpx.RouteDescriptor {
	t.Helper()

	router := httpx.NewRouter(httpx.Config{})
	router.Post[createUserRequest, userResponse]("/users/{id}", func(_ context.Context, in createUserRequest) (userResponse, error) {
		return userResponse{ID: in.ID, Name: in.Name}, nil
	}).
		Name("users.create").
		HandlerSymbol("controller.Create").
		RequirePermission("users.write").
		RatePolicy("users.write").
		Origin(httpx.SourceRange{File: "internal/users/routes.go", StartLine: 12, StartColumn: 1, EndLine: 18, EndColumn: 2})
	router.Get[struct{}, healthResponse]("/health", func(_ context.Context, _ struct{}) (healthResponse, error) {
		return healthResponse{Status: "ok"}, nil
	}).
		Name("health.get").
		HandlerSymbol("controller.Health").
		Origin(httpx.SourceRange{File: "internal/health/routes.go", StartLine: 8, StartColumn: 1, EndLine: 10, EndColumn: 2})

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	return router.Descriptors()
}

func project(t *testing.T, routes []httpx.RouteDescriptor) []descriptor.Descriptor {
	t.Helper()
	descriptors, err := descriptor.FromRoutes(routes)
	if err != nil {
		t.Fatalf("FromRoutes: %v", err)
	}
	return descriptors
}

// TestGolden pins the JSON bytes. Run `go test ./descriptor -run TestGolden
// -update` after a deliberate change, then read the diff of testdata/routes.json.
func TestGolden(t *testing.T) {
	rendered, err := descriptor.JSON(project(t, routes(t)))
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}

	path := filepath.Join("testdata", "routes.json")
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
		t.Errorf("descriptor JSON drifted from %s\n--- got ---\n%s\n--- want ---\n%s", path, rendered, want)
	}
}

// TestJSONIsByteStable covers the first acceptance criterion: two runs over the
// same registrations, and the same registrations in the other order, produce the
// same bytes.
func TestJSONIsByteStable(t *testing.T) {
	first := project(t, routes(t))
	second := project(t, routes(t))

	one, err := descriptor.JSON(first)
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	two, err := descriptor.JSON(second)
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if !bytes.Equal(one, two) {
		t.Fatal("two projections of the same registrations produced different bytes")
	}

	reversed := routes(t)
	for left, right := 0, len(reversed)-1; left < right; left, right = left+1, right-1 {
		reversed[left], reversed[right] = reversed[right], reversed[left]
	}
	third, err := descriptor.JSON(project(t, reversed))
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if !bytes.Equal(one, third) {
		t.Error("reversing the registration order changed the descriptor bytes")
	}
}

// TestEveryDescriptorCarriesTheRequiredFields covers the second acceptance
// criterion: a schema version, a kind-prefixed ID, a source span and an evidence
// category on every node.
func TestEveryDescriptorCarriesTheRequiredFields(t *testing.T) {
	descriptors := project(t, routes(t))
	if len(descriptors) != 5 {
		t.Fatalf("projected %d descriptors, want 5 (2 routes, 3 DTOs)", len(descriptors))
	}

	kinds := map[descriptor.Kind]int{}
	for _, node := range descriptors {
		if err := node.Validate(); err != nil {
			t.Errorf("%q: %v", node.Name, err)
		}
		if node.ID == "" {
			t.Errorf("%q: empty node ID", node.Name)
		}
		wantVersion := contracts.SchemaVersion{Major: 1}
		if node.SchemaVersion != wantVersion {
			t.Errorf("%q: SchemaVersion = %s, want 1", node.Name, node.SchemaVersion)
		}
		if node.Evidence != descriptor.EvidenceDeclared {
			t.Errorf("%q: Evidence = %q, want declared", node.Name, node.Evidence)
		}
		if node.Source.File == "" || node.Source.StartLine == 0 {
			t.Errorf("%q: source span = %+v, want a named file and a start line", node.Name, node.Source)
		}
		kinds[node.Kind]++
	}
	if kinds[descriptor.KindRoute] != 2 {
		t.Errorf("route nodes = %d, want 2", kinds[descriptor.KindRoute])
	}
	if kinds[descriptor.KindDTO] != 3 {
		t.Errorf("DTO nodes = %d, want 3", kinds[descriptor.KindDTO])
	}
}

// TestKindsMatchIntelligenceVocabulary records the cross-check against
// ../intelligence/docs/adr/0001-public-contract.md, whose NodeRoute is "route"
// and NodeDTO is "DTO". The literals are asserted here rather than imported,
// because this module must not depend on the graph library.
func TestKindsMatchIntelligenceVocabulary(t *testing.T) {
	if got := string(descriptor.KindRoute); got != "route" {
		t.Errorf("KindRoute = %q, want %q (intelligence NodeRoute)", got, "route")
	}
	if got := string(descriptor.KindDTO); got != "DTO" {
		t.Errorf("KindDTO = %q, want %q (intelligence NodeDTO)", got, "DTO")
	}
}

// TestDTONodesAreDeduplicated checks one node per distinct DTO reference even
// when two routes return the same type.
func TestDTONodesAreDeduplicated(t *testing.T) {
	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, healthResponse]("/health", func(_ context.Context, _ struct{}) (healthResponse, error) {
		return healthResponse{Status: "ok"}, nil
	}).Name("health.get")
	router.Get[struct{}, healthResponse]("/ready", func(_ context.Context, _ struct{}) (healthResponse, error) {
		return healthResponse{Status: "ready"}, nil
	}).Name("ready.get")

	descriptors := project(t, router.Descriptors())
	count := 0
	for _, node := range descriptors {
		if node.Kind == descriptor.KindDTO {
			count++
		}
	}
	if count != 1 {
		t.Errorf("DTO nodes = %d, want 1 for two routes returning the same type", count)
	}
}

// TestEmptyInputStructHasNoDTONode keeps the conventional "no input" type out of
// the graph: struct{} describes no shape to reference.
func TestEmptyInputStructHasNoDTONode(t *testing.T) {
	descriptors := project(t, routes(t))
	for _, node := range descriptors {
		if strings.Contains(node.Name, "struct {}") {
			t.Errorf("descriptor %q projects an anonymous empty struct", node.Name)
		}
	}
}

// TestSourcesWithoutARangeStayEmpty checks the legal zero span: it means "not
// statically located", never "verified".
func TestSourcesWithoutARangeStayEmpty(t *testing.T) {
	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, healthResponse]("/health", func(_ context.Context, _ struct{}) (healthResponse, error) {
		return healthResponse{Status: "ok"}, nil
	}).Name("health.get")

	for _, node := range project(t, router.Descriptors()) {
		if !node.Source.IsZero() {
			t.Errorf("%q: source span = %+v, want the zero span", node.Name, node.Source)
		}
	}
}

func TestUnnamedRouteIsRejected(t *testing.T) {
	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, healthResponse]("/health", func(_ context.Context, _ struct{}) (healthResponse, error) {
		return healthResponse{Status: "ok"}, nil
	})

	if _, err := descriptor.FromRoutes(router.Descriptors()); err == nil {
		t.Fatal("FromRoutes accepted a route with no name")
	}
}

func TestDuplicateRouteNamesAreRejected(t *testing.T) {
	router := httpx.NewRouter(httpx.Config{})
	for _, pattern := range []string{"/one", "/two"} {
		router.Handle(http.MethodGet, pattern, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).Name("routes.same")
	}

	if _, err := descriptor.FromRoutes(router.Descriptors()); err == nil {
		t.Fatal("FromRoutes accepted two routes with the same name")
	}
}

// TestUnprojectableRouteNameIsRejected keeps a name that would read differently
// from the node ID out of the graph: surrounding whitespace is invisible.
func TestUnprojectableRouteNameIsRejected(t *testing.T) {
	router := httpx.NewRouter(httpx.Config{})
	router.Handle(http.MethodGet, "/one", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).Name(" routes.same")

	if _, err := descriptor.FromRoutes(router.Descriptors()); err == nil {
		t.Fatal("FromRoutes accepted a route name with surrounding whitespace")
	}
}

// TestCaseDistinctRouteNamesStayDistinct is the reason the ID is not a
// contracts.QualifiedID: lowercasing a name to fit that alphabet collapses two
// routes into one identifier and reports a duplicate that does not exist.
func TestCaseDistinctRouteNamesStayDistinct(t *testing.T) {
	router := httpx.NewRouter(httpx.Config{})
	router.Handle(http.MethodGet, "/one", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).Name("routes.same")
	router.Handle(http.MethodGet, "/two", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).Name("Routes.Same")

	ids := map[string]struct{}{}
	for _, node := range project(t, router.Descriptors()) {
		if node.Kind != descriptor.KindRoute {
			continue
		}
		ids[node.ID] = struct{}{}
	}
	if len(ids) != 2 {
		t.Errorf("route IDs = %v, want two distinct IDs", ids)
	}
}

func TestValidateRejectsIncompleteDescriptor(t *testing.T) {
	valid := descriptor.Descriptor{
		SchemaVersion: descriptor.SchemaVersion,
		ID:            "route:users.create",
		Kind:          descriptor.KindRoute,
		Name:          "users.create",
		Source:        contracts.SourceSpan{File: "routes.go", StartLine: 3},
		Evidence:      descriptor.EvidenceDeclared,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid descriptor: %v", err)
	}

	tests := map[string]func(*descriptor.Descriptor){
		"zero id":           func(d *descriptor.Descriptor) { d.ID = "" },
		"id without a kind": func(d *descriptor.Descriptor) { d.ID = "users.create" },
		"id for another kind": func(d *descriptor.Descriptor) {
			d.ID = "dto:users.create"
		},
		"unknown kind":     func(d *descriptor.Descriptor) { d.Kind = "service" },
		"empty name":       func(d *descriptor.Descriptor) { d.Name = "" },
		"unknown evidence": func(d *descriptor.Descriptor) { d.Evidence = "certain" },
		"future schema":    func(d *descriptor.Descriptor) { d.SchemaVersion = contracts.SchemaVersion{Major: 2} },
		"span without file": func(d *descriptor.Descriptor) {
			d.Source = contracts.SourceSpan{StartLine: 3}
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			broken := valid
			mutate(&broken)
			if err := broken.Validate(); err == nil {
				t.Error("Validate accepted an incomplete descriptor")
			}
		})
	}
}
