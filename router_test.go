package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/concertalis/validator"
)

type createUserRequest struct {
	Name string `json:"name"`
}

func TestValidateWithRejectsDifferentInputType(t *testing.T) {
	t.Parallel()

	var reported error
	router := NewRouter(Config{OnError: func(_ context.Context, _ RouteInfo, err error) { reported = err }})
	router.Post("/", func(context.Context, *createUserRequest) (emptyResponse, error) {
		t.Error("handler ran with an incompatible validator")
		return emptyResponse{}, nil
	}).ValidateWith(func(createUserRequest, Bindings) validator.Violations { return nil })
	if _, ok := errors.AsType[*RouteError](router.Validate()); !ok {
		t.Fatal("Validate did not report an incompatible validator as a RouteError")
	}
	rec := serve(t, router, http.MethodPost, "/", `{}`)
	if rec.Code != http.StatusInternalServerError || !errors.Is(reported, ErrInvalidRoute) {
		t.Fatalf("got %d %s, reported %v; want a 500 and route error", rec.Code, rec.Body, reported)
	}
}

func TestValidateChecksBindingDeclarations(t *testing.T) {
	t.Parallel()

	type shared struct {
		ID   string `path:"id"`
		Name string `json:"id"`
	}
	router := NewRouter(Config{})
	handler := func(context.Context, shared) (emptyResponse, error) { return emptyResponse{}, nil }
	router.Post("/has/{id...}", handler)
	router.Post("/missing/{other}", handler)
	router.Get("/bad", func(context.Context, struct {
		Limit *int `query:"limit"`
	},
	) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Status(42)
	err := router.Validate()
	if !errors.Is(err, ErrInvalidRoute) {
		t.Fatalf("Validate = %v, want registration errors", err)
	}
	for _, diagnostic := range []string{
		`POST /has/{id...}: binding name "id" is used by path and body`,
		`POST /missing/{other}: path field "id" is missing from the pattern`,
		`GET /bad: query field "limit" cannot bind *int`,
		`GET /bad: invalid HTTP status 42`,
	} {
		if !strings.Contains(err.Error(), diagnostic) {
			t.Errorf("missing %q in %v", diagnostic, err)
		}
	}
}

func TestRouteBodyLimitIncludesRawRoutesAndOverrides(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{MaxBodyBytes: 2})
	read := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, err := io.Copy(io.Discard, req.Body); err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			t.Errorf("unexpected read error: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	router.Handle(http.MethodPost, "/raw", read)
	router.Handle(http.MethodPost, "/upload", read).MaxBodyBytes(4)
	router.Handle(http.MethodPost, "/unlimited", read).MaxBodyBytes(-1)
	router.Post("/default", func(context.Context, struct{}) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).MaxBodyBytes(0)
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/raw", "123", http.StatusRequestEntityTooLarge},
		{"/upload", "1234", http.StatusNoContent},
		{"/upload", "12345", http.StatusRequestEntityTooLarge},
		{"/unlimited", "12345", http.StatusNoContent},
		{"/default", "{ }", http.StatusOK},
	} {
		if rec := serve(t, router, http.MethodPost, tc.path, tc.body); rec.Code != tc.status {
			t.Errorf("%s: got %d %s, want %d", tc.path, rec.Code, rec.Body, tc.status)
		}
	}
}

func TestExplicitResponseDescriptorStatuses(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	noContent := router.Delete("/item", func(context.Context, emptyRequest) (*NoContentResponse, error) {
		return NoContent(), nil
	})
	redirect := router.Get("/old", func(context.Context, emptyRequest) (*RedirectResponse, error) {
		return Redirect(http.StatusFound, "/new"), nil
	})
	for _, tc := range []struct {
		route *Route
		want  int
	}{{noContent, http.StatusNoContent}, {redirect, http.StatusFound}} {
		d := tc.route.Descriptor()
		if !slices.Equal(d.Response.Statuses, []int{tc.want}) {
			t.Errorf("%s: described %v, want [%d]", d.Pattern, d.Response.Statuses, tc.want)
		}
	}
}

func TestDescriptorNonStructInputsUseJSONBody(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[map[string]string, emptyResponse]("/map", func(context.Context, map[string]string) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("map.input")
	router.Post[[]string, emptyResponse]("/slice", func(context.Context, []string) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("slice.input")
	router.Post[json.RawMessage, emptyResponse]("/raw", func(context.Context, json.RawMessage) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("raw.input")
	router.Post[[]descriptorItem, emptyResponse]("/items", func(_ context.Context, in []descriptorItem) (emptyResponse, error) {
		if len(in) != 1 || in[0].Name != "Ada" || in[0].Page != 2 {
			t.Errorf("slice of structs bound: got %+v", in)
		}
		return emptyResponse{}, nil
	}).Name("items.input")
	router.Post[struct{}, emptyResponse]("/empty", func(context.Context, struct{}) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("empty.input")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	descriptors := map[string]RouteDescriptor{}
	for _, descriptor := range router.Descriptors() {
		descriptors[descriptor.Name] = descriptor
	}
	for _, name := range []string{"map.input", "slice.input", "raw.input", "items.input"} {
		descriptor := descriptors[name]
		if !slices.Equal(descriptor.Request.Sources, []Source{SourceBody}) {
			t.Errorf("%s sources: got %v, want [body]", name, descriptor.Request.Sources)
		}
		if !slices.Equal(descriptor.Request.ContentTypes, []string{"application/json"}) {
			t.Errorf("%s content types: got %v, want [application/json]", name, descriptor.Request.ContentTypes)
		}
	}
	empty := descriptors["empty.input"]
	if len(empty.Request.Sources) != 0 {
		t.Errorf("struct{} sources: got %v, want none", empty.Request.Sources)
	}
	if len(empty.Request.ContentTypes) != 0 {
		t.Errorf("struct{} content types: got %v, want none", empty.Request.ContentTypes)
	}

	rec := serve(t, router, http.MethodPost, "/items", `[{"name":"Ada","page":2}]`)
	if rec.Code != http.StatusOK {
		t.Fatalf("slice of structs status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	rec = serve(t, router, http.MethodPost, "/map", `{"a":"b"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("map input status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	rec = serve(t, router, http.MethodPost, "/raw", `{"a":1}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("raw input status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
}

type userResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type emptyRequest struct{}

type emptyResponse struct{}

type descriptorItem struct {
	Name string `json:"name"`
	Page int    `json:"page" query:"page"`
}

type userController struct{}

func (userController) Create(_ context.Context, in createUserRequest) (userResponse, error) {
	return userResponse{ID: "1", Name: in.Name}, nil
}

func (userController) List(_ context.Context, _ emptyRequest) ([]userResponse, error) {
	return []userResponse{{ID: "1", Name: "Ada"}}, nil
}

func (userController) Remove(_ context.Context, _ emptyRequest) (*NoContentResponse, error) {
	return NoContent(), nil
}

func noop(next http.Handler) http.Handler { return next }

// serve runs one in-memory request through the handler and returns the
// recorder, so a test never opens a socket.
func serve(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// TestSpecExampleServesCreated registers the specification §4 expression
// exactly as it is written and serves it.
func TestSpecExampleServesCreated(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	route := router.Post[createUserRequest, userResponse]("/users", userController{}.Create).
		Name("users.create").
		HandlerSymbol("userController.Create").
		RequirePermission("users.write").
		Status(http.StatusCreated)

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/users", `{"name":"Ada"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /users status: got %d, want %d (body %s)", rec.Code, http.StatusCreated, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("POST /users content type: got %q, want application/json", got)
	}
	var created userResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created response: %v", err)
	}
	if created.Name != "Ada" || created.ID != "1" {
		t.Errorf("created response: got %+v, want ID 1 and name Ada", created)
	}

	descriptor := route.Descriptor()
	if descriptor.SchemaVersion != 1 {
		t.Errorf("descriptor schema version: got %d, want 1", descriptor.SchemaVersion)
	}
	if descriptor.Name != "users.create" {
		t.Errorf("descriptor name: got %q, want users.create", descriptor.Name)
	}
	if descriptor.Method != http.MethodPost || descriptor.Pattern != "/users" {
		t.Errorf("descriptor route: got %s %s, want POST /users", descriptor.Method, descriptor.Pattern)
	}
	if descriptor.Handler != "userController.Create" {
		t.Errorf("descriptor handler: got %q", descriptor.Handler)
	}
	if descriptor.Request.DTO != "httpx.createUserRequest" {
		t.Errorf("descriptor request DTO: got %q, want httpx.createUserRequest", descriptor.Request.DTO)
	}
	if !slices.Equal(descriptor.Request.Sources, []Source{SourceBody}) {
		t.Errorf("descriptor request sources: got %v, want [body]", descriptor.Request.Sources)
	}
	if !slices.Equal(descriptor.Request.ContentTypes, []string{"application/json"}) {
		t.Errorf("descriptor request content types: got %v", descriptor.Request.ContentTypes)
	}
	if descriptor.Response.DTO != "httpx.userResponse" {
		t.Errorf("descriptor response DTO: got %q, want httpx.userResponse", descriptor.Response.DTO)
	}
	if !slices.Equal(descriptor.Response.Statuses, []int{http.StatusCreated}) {
		t.Errorf("descriptor statuses: got %v, want [201]", descriptor.Response.Statuses)
	}
	if descriptor.Response.ErrorSchema != "application/problem+json" {
		t.Errorf("descriptor error schema: got %q", descriptor.Response.ErrorSchema)
	}
	if !slices.Equal(descriptor.Permissions, []string{"users.write"}) {
		t.Errorf("descriptor permissions: got %v", descriptor.Permissions)
	}
}

// TestDuplicateRouteNameFailsRegistration covers the first acceptance
// criterion: two routes with the same name fail registration.
func TestDuplicateRouteNameFailsRegistration(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, emptyResponse]("/one", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("duplicate")
	router.Get[emptyRequest, emptyResponse]("/two", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("duplicate")

	err := router.Validate()
	if err == nil {
		t.Fatal("Validate: got nil, want a duplicate-name error")
	}
	if !errors.Is(err, ErrInvalidRoute) {
		t.Errorf("Validate error does not wrap ErrInvalidRoute: %v", err)
	}
	var routeErr *RouteError
	if !errors.As(err, &routeErr) {
		t.Fatalf("Validate error does not contain *RouteError: %v", err)
	}
	if !strings.Contains(routeErr.Problem, `duplicate route name "duplicate"`) {
		t.Errorf("duplicate name problem: got %q", routeErr.Problem)
	}
}

// TestAmbiguousPatternFailsRegistration covers ambiguous patterns, which the
// mux reports by panicking during registration.
func TestAmbiguousPatternFailsRegistration(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, emptyResponse]("/users/{id}", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("users.show")
	router.Get[emptyRequest, emptyResponse]("/users/{name}", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("users.by_name")

	err := router.Validate()
	if err == nil {
		t.Fatal("Validate: got nil, want an ambiguous-pattern error")
	}
	if !errors.Is(err, ErrInvalidRoute) {
		t.Errorf("Validate error does not wrap ErrInvalidRoute: %v", err)
	}
	var routeErr *RouteError
	if !errors.As(err, &routeErr) {
		t.Fatalf("Validate error does not contain *RouteError: %v", err)
	}
	if !strings.Contains(routeErr.Problem, "conflict") {
		t.Errorf("ambiguous pattern problem: got %q", routeErr.Problem)
	}
}

func TestDuplicateMethodAndPatternFailsRegistration(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, emptyResponse]("/twice", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("first")
	router.Get[emptyRequest, emptyResponse]("/twice", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("second")

	err := router.Validate()
	if err == nil {
		t.Fatal("Validate: got nil, want a duplicate pattern error")
	}
	if !strings.Contains(err.Error(), "duplicate method and pattern") {
		t.Errorf("Validate error: got %v, want duplicate method and pattern", err)
	}
}

func TestTypedMethodsRegisterAndServe(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, []userResponse]("/users", userController{}.List).Name("users.index")
	router.Post[createUserRequest, userResponse]("/users", userController{}.Create).Name("users.store").Status(http.StatusCreated)
	router.Put[createUserRequest, userResponse]("/users/{id}", userController{}.Create).Name("users.replace")
	router.Patch[createUserRequest, userResponse]("/users/{id}", userController{}.Create).Name("users.amend")
	router.Delete[emptyRequest, *NoContentResponse]("/users/{id}", userController{}.Remove).Name("users.destroy")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := len(router.Descriptors()); got != 5 {
		t.Fatalf("descriptor count: got %d, want 5", got)
	}

	for _, test := range []struct {
		method string
		target string
		body   string
		status int
	}{
		{method: http.MethodGet, target: "/users", status: http.StatusOK},
		{method: http.MethodPost, target: "/users", body: `{"name":"Ada"}`, status: http.StatusCreated},
		{method: http.MethodPut, target: "/users/1", body: `{"name":"Grace"}`, status: http.StatusOK},
		{method: http.MethodPatch, target: "/users/1", body: `{"name":"Grace"}`, status: http.StatusOK},
		{method: http.MethodDelete, target: "/users/1", status: http.StatusNoContent},
	} {
		rec := serve(t, router, test.method, test.target, test.body)
		if rec.Code != test.status {
			t.Errorf("%s %s status: got %d, want %d (body %s)", test.method, test.target, rec.Code, test.status, rec.Body.String())
		}
	}
}

func TestRawHandlerRegisters(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	route := router.Handle(http.MethodGet, "/health", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).Name("health")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	rec := serve(t, router, http.MethodGet, "/health", "")
	if rec.Code != http.StatusNoContent {
		t.Errorf("GET /health status: got %d, want %d", rec.Code, http.StatusNoContent)
	}

	descriptor := route.Descriptor()
	if descriptor.Request.DTO != "" || descriptor.Response.DTO != "" {
		t.Errorf("raw route DTO references: got request %q response %q, want empty", descriptor.Request.DTO, descriptor.Response.DTO)
	}
	if descriptor.Response.ErrorSchema != "application/problem+json" {
		t.Errorf("raw route error schema: got %q", descriptor.Response.ErrorSchema)
	}
}

func TestNilHandlerFailsValidation(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, emptyResponse]("/missing", nil)

	err := router.Validate()
	if err == nil {
		t.Fatal("Validate: got nil, want a nil-handler error")
	}
	if !strings.Contains(err.Error(), "nil handler") {
		t.Errorf("Validate error: got %v, want nil handler", err)
	}
}

func TestDescriptorsAreSortedAndCopied(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, emptyResponse]("/z", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("zebra").RequirePermission("z.read")
	router.Get[emptyRequest, emptyResponse]("/a", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("alpha").RequirePermission("a.read")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	first := router.Descriptors()
	second := router.Descriptors()
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Descriptors are not stable:\nfirst:  %+v\nsecond: %+v", first, second)
	}
	if first[0].Name != "alpha" || first[1].Name != "zebra" {
		t.Errorf("descriptor order: got %q then %q, want alpha then zebra", first[0].Name, first[1].Name)
	}

	first[0].Permissions[0] = "mutated"
	first[0].Request.Sources = append(first[0].Request.Sources, SourcePath)
	again := router.Descriptors()
	if again[0].Permissions[0] != "a.read" {
		t.Errorf("Descriptors permissions are shared: got %q", again[0].Permissions[0])
	}
	if len(again[0].Request.Sources) != 0 {
		t.Errorf("Descriptors sources are shared: got %v", again[0].Request.Sources)
	}
}

func TestProblemAndInternalErrorResponses(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, userResponse]("/problem", func(context.Context, emptyRequest) (userResponse, error) {
		return userResponse{}, NewProblem(http.StatusUnprocessableEntity, "USER_INVALID", "Invalid user").
			WithDetail("The name is required.").
			WithFieldProblems(FieldProblem{Field: "name", Code: "REQUIRED"})
	}).Name("problem")
	router.Get[emptyRequest, userResponse]("/failure", func(context.Context, emptyRequest) (userResponse, error) {
		return userResponse{}, errors.New("database password is hunter2")
	}).Name("failure")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodGet, "/problem", "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("problem status: got %d, want 422", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("problem content type: got %q", got)
	}

	rec = serve(t, router, http.MethodGet, "/failure", "")
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("internal error status: got %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "hunter2") {
		t.Errorf("internal error body leaked the original error: %s", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("internal error content type: got %q", got)
	}
}

func TestRouteErrorRendering(t *testing.T) {
	t.Parallel()

	routeError := &RouteError{Method: http.MethodGet, Pattern: "/broken", Problem: "boom"}
	if got, want := routeError.Error(), "httpx: invalid route GET /broken: boom"; got != want {
		t.Errorf("RouteError.Error: got %q, want %q", got, want)
	}
	if !errors.Is(routeError, ErrInvalidRoute) {
		t.Error("RouteError does not unwrap to ErrInvalidRoute")
	}
	if got := (&RouteError{Problem: "boom"}).Error(); got != "httpx: invalid route: boom" {
		t.Errorf("bare RouteError.Error: got %q", got)
	}
}
