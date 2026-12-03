package httpx_test

// Runnable examples for the v0.1.0 public entry points. They live in the
// external test package so every line is compiled and executed against the
// exported API only, which is what a consumer sees.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	httpx "github.com/concertalis/http"
	"github.com/concertalis/validator"
)

// createUserRequest is a typed input DTO: an untagged field is decoded from the
// JSON body.
type createUserRequest struct {
	Name string `json:"name"`
}

// userResponse is a typed output DTO, encoded as application/json.
type userResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// serve sends one request through a handler and returns the recorder, so an
// example can assert on a real net/http round trip.
func serve(handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, target, strings.NewReader(body)))
	return recorder
}

// ExampleNewRouter builds a router, registers a typed route and serves it over
// the standard http.Handler interface. There is no global router and no server:
// the caller owns http.Server.
func ExampleNewRouter() {
	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, userResponse]("/users/{id}", func(_ context.Context, _ struct{}) (userResponse, error) {
		return userResponse{ID: "42", Name: "Ada"}, nil
	})

	recorder := serve(router, http.MethodGet, "/users/42", "")
	fmt.Println(recorder.Code)
	fmt.Println(strings.TrimSpace(recorder.Body.String()))
	// Output:
	// 200
	// {"id":"42","name":"Ada"}
}

// ExampleRouter_Post registers a typed POST route: the request body is decoded
// into the input DTO, the output DTO is JSON-encoded, and Status sets the
// success status.
func ExampleRouter_Post() {
	router := httpx.NewRouter(httpx.Config{})
	router.Post[createUserRequest, userResponse]("/users", func(_ context.Context, in createUserRequest) (userResponse, error) {
		return userResponse{ID: "1", Name: in.Name}, nil
	}).Name("users.create").Status(http.StatusCreated)

	recorder := serve(router, http.MethodPost, "/users", `{"name":"Ada"}`)
	fmt.Println(recorder.Code)
	fmt.Println(recorder.Header().Get("Content-Type"))
	fmt.Println(strings.TrimSpace(recorder.Body.String()))
	// Output:
	// 201
	// application/json
	// {"id":"1","name":"Ada"}
}

// ExampleBindings_Presence distinguishes the three facts a request can carry:
// a field the source did not contain, an explicit null, and a supplied value
// including the zero value.
func ExampleBindings_Presence() {
	router := httpx.NewRouter(httpx.Config{})
	router.Post[createUserRequest, userResponse]("/users", func(_ context.Context, in createUserRequest) (userResponse, error) {
		return userResponse{Name: in.Name}, nil
	}).ValidateWith(func(_ createUserRequest, bindings httpx.Bindings) validator.Violations {
		fmt.Println(bindings.Presence("name"))
		return nil
	})

	for _, body := range []string{`{}`, `{"name":null}`, `{"name":""}`} {
		serve(router, http.MethodPost, "/users", body)
	}
	// Output:
	// absent
	// null
	// present
}

// ExampleRoute_ValidateWith installs the application's validation step. The
// binding decides whether validator sees an absent field, a null or a value;
// every violation becomes one field entry of a 422 problem, so a client sees
// all failing paths in one response.
func ExampleRoute_ValidateWith() {
	router := httpx.NewRouter(httpx.Config{})
	router.Post[createUserRequest, userResponse]("/users", func(_ context.Context, in createUserRequest) (userResponse, error) {
		return userResponse{Name: in.Name}, nil
	}).ValidateWith(func(in createUserRequest, bindings httpx.Bindings) validator.Violations {
		field := validator.Present(in.Name)
		switch bindings.Presence("name") {
		case httpx.PresenceAbsent:
			field = validator.Absent[string]()
		case httpx.PresenceNull:
			field = validator.Null[string]()
		}
		return validator.Required[string]("name").Check(field)
	})

	missing := serve(router, http.MethodPost, "/users", `{}`)
	fmt.Println(missing.Code)
	var problem httpx.Problem
	if err := json.Unmarshal(missing.Body.Bytes(), &problem); err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(problem.Code, problem.Errors[0].Field, problem.Errors[0].Code)

	offered := serve(router, http.MethodPost, "/users", `{"name":""}`)
	fmt.Println(offered.Code)
	// Output:
	// 422
	// VALIDATION_FAILED name required
	// 200
}

// ExampleProblem builds an RFC 9457 problem, which is both a response and a Go
// error, and writes it as application/problem+json.
func ExampleProblem() {
	problem := httpx.NewProblem(http.StatusNotFound, "USER_NOT_FOUND", "User not found").
		WithDetail("No user has that identifier.").
		WithFieldProblems(httpx.FieldProblem{
			Field:   "id",
			Message: "users.not_found",
			Code:    "UNKNOWN_ID",
		})

	recorder := httptest.NewRecorder()
	if err := problem.WriteTo(recorder); err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(recorder.Code)
	fmt.Println(recorder.Header().Get("Content-Type"))
	fmt.Println(strings.TrimSpace(recorder.Body.String()))
	fmt.Println(problem.Error())
	// Output:
	// 404
	// application/problem+json
	// {"type":"about:blank","title":"User not found","detail":"No user has that identifier.","code":"USER_NOT_FOUND","errors":[{"field":"id","message":"users.not_found","code":"UNKNOWN_ID"}],"status":404}
	// USER_NOT_FOUND: User not found
}
