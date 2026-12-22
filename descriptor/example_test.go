package descriptor_test

import (
	"context"
	"fmt"

	httpx "github.com/concertalis/http"
	"github.com/concertalis/http/descriptor"
)

type exampleUser struct {
	ID   string
	Name string
}

// ExampleGraphFromRoutes builds the route graph: route, DTO, handler and
// permission nodes with the declared edges between them.
func ExampleGraphFromRoutes() {
	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, exampleUser]("/users/{id}", func(_ context.Context, _ struct{}) (exampleUser, error) {
		return exampleUser{ID: "1", Name: "Ada"}, nil
	}).
		Name("users.show").
		HandlerSymbol("users.Controller.Show").
		RequirePermission("users.read").
		Origin(httpx.SourceRange{File: "internal/users/routes.go", StartLine: 12})

	graph, err := descriptor.GraphFromRoutes(router.Descriptors())
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, edge := range graph.Edges {
		fmt.Printf("%s -%s-> %s (%s)\n", edge.From, edge.Kind, edge.To, edge.Evidence)
	}
	// Output:
	// route:users.show -authorizes-> permission:users.read (internal/users/routes.go:12 registers users.show)
	// route:users.show -handles-> handler:users.Controller.Show (internal/users/routes.go:12 registers users.show)
	// route:users.show -returns-> dto:descriptor_test.exampleUser (internal/users/routes.go:12 registers users.show)
}
