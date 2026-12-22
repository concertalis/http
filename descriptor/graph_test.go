package descriptor_test

import (
	"bytes"
	"context"
	"testing"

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
