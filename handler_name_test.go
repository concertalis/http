package httpx

import (
	"context"
	"net/http"
	"testing"
)

type pointerController struct{}

func (*pointerController) Get(_ context.Context, in createUserRequest) (userResponse, error) {
	return userResponse{ID: "1", Name: in.Name}, nil
}

func namedHandler(_ context.Context, in createUserRequest) (userResponse, error) {
	return userResponse{ID: "1", Name: in.Name}, nil
}

func genericHandler[T any](_ context.Context, in createUserRequest) (userResponse, error) {
	return userResponse{ID: "1", Name: in.Name}, nil
}

func namedRawHandler(http.ResponseWriter, *http.Request) {}

type customHandler struct{}

func (*customHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

type genericRawHandler[T any] struct{ _ T }

func (genericRawHandler[T]) ServeHTTP(http.ResponseWriter, *http.Request) {}

// TestHandlerNameFromRuntimeCoversTheRuntimeTable pins the conversion from a
// runtime function name to the symbol spelling intelligence uses.
func TestHandlerNameFromRuntimeCoversTheRuntimeTable(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"example.com/app/users.List":                      "example.com/app/users.List",
		"example.com/app/users.(*Controller).Get-fm":      "example.com/app/users.Controller.Get",
		"example.com/app/users.Controller.Get-fm":         "example.com/app/users.Controller.Get",
		"example.com/app/users.Get[...]":                  "example.com/app/users.Get",
		"example.com/app.Routes.func1":                    "",
		"example.com/app.func1":                           "",
		"main.List":                                       "main.List",
		"example.com/app/yaml%2ev3.List":                  "example.com/app/yaml.v3.List",
		"example.com/app/yaml%2ev3.(*Controller).Get-fm":  "example.com/app/yaml.v3.Controller.Get",
		"example.com/app/users.(*Controller).Get[...]-fm": "example.com/app/users.Controller.Get",
	}
	for runtimeName, want := range tests {
		if got := handlerNameFromRuntime(runtimeName); got != want {
			t.Errorf("handlerNameFromRuntime(%q) = %q, want %q", runtimeName, got, want)
		}
	}
}

// TestDescriptorHandlerNamesComeFromRegistrations checks that the default
// handler name is read from the registered function, that an explicit
// HandlerSymbol wins, and that raw handlers are named without invoking them.
func TestDescriptorHandlerNamesComeFromRegistrations(t *testing.T) {
	t.Parallel()

	const module = "github.com/concertalis/http"
	called := false
	router := NewRouter(Config{})
	router.Get[createUserRequest, userResponse]("/named", namedHandler).Name("named")
	router.Post[createUserRequest, userResponse]("/value-method", userController{}.Create).Name("value_method")
	router.Put[createUserRequest, userResponse]("/pointer-method", (&pointerController{}).Get).Name("pointer_method")
	router.Patch[createUserRequest, userResponse]("/generic", genericHandler[struct{}]).Name("generic")
	router.Get[emptyRequest, emptyResponse]("/anonymous", func(context.Context, emptyRequest) (emptyResponse, error) {
		called = true
		return emptyResponse{}, nil
	}).Name("anonymous")
	router.Post[createUserRequest, userResponse]("/explicit", namedHandler).
		Name("explicit").
		HandlerSymbol("controller.Create")
	router.Handle(http.MethodGet, "/raw-named", http.HandlerFunc(namedRawHandler)).Name("raw_named")
	router.Handle(http.MethodGet, "/raw-anonymous", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	})).Name("raw_anonymous")
	router.Handle(http.MethodGet, "/raw-custom", &customHandler{}).Name("raw_custom")
	router.Handle(http.MethodGet, "/raw-generic", genericRawHandler[userResponse]{}).Name("raw_generic")
	router.Handle(http.MethodGet, "/raw-generic-pointer", &genericRawHandler[map[string][]userResponse]{}).Name("raw_generic_pointer")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	want := map[string]string{
		"named":               module + ".namedHandler",
		"value_method":        module + ".userController.Create",
		"pointer_method":      module + ".pointerController.Get",
		"generic":             module + ".genericHandler",
		"anonymous":           "",
		"explicit":            "controller.Create",
		"raw_named":           module + ".namedRawHandler",
		"raw_anonymous":       "",
		"raw_custom":          module + ".customHandler.ServeHTTP",
		"raw_generic":         module + ".genericRawHandler.ServeHTTP",
		"raw_generic_pointer": module + ".genericRawHandler.ServeHTTP",
	}
	for _, descriptor := range router.Descriptors() {
		if got, ok := want[descriptor.Name]; ok && descriptor.Handler != got {
			t.Errorf("%s handler = %q, want %q", descriptor.Name, descriptor.Handler, got)
		}
		if _, ok := want[descriptor.Name]; !ok {
			t.Errorf("unexpected descriptor %q", descriptor.Name)
		}
	}
	if called {
		t.Error("building descriptors called a handler")
	}
}
