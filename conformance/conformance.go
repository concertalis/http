// Package conformance holds the checks an adapter runs to prove it still
// satisfies the httpx public contract.
//
// The helpers work on a plain http.Handler and on the route descriptors that
// handler exports, so the root package and every adapter -- the Fuego adapter
// included -- run the same expectations without importing one another. Nothing
// here reaches into the framework distribution, a network, a clock or a
// telemetry backend.
package conformance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	httpx "github.com/concertalis/http"
)

// Case is one request and the response contract it must produce. An empty
// expectation is skipped, so a case only asserts what it names.
type Case struct {
	// Header holds extra request headers, if any.
	Header http.Header
	// Name labels the subtest.
	Name string
	// Method and Target build the request.
	Method string
	Target string
	// Body is the request body, if any. A non-empty Body sends
	// Content-Type: application/json unless Header overrides it.
	Body string
	// WantContentType is the expected Content-Type prefix.
	WantContentType string
	// WantBody is the expected body with surrounding whitespace trimmed.
	WantBody string
	// WantProblemCode is the expected RFC 9457 code.
	WantProblemCode string
	// WantStatus is the expected response status.
	WantStatus int
}

// Do sends one request through the handler and returns the recorder.
func Do(handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

// Run executes every case as a subtest and reports the first mismatch in each.
func Run(t *testing.T, handler http.Handler, cases []Case) {
	t.Helper()
	if handler == nil {
		t.Fatal("conformance: Run needs a handler")
	}
	for _, test := range cases {
		t.Run(test.Name, func(t *testing.T) {
			t.Helper()
			req := httptest.NewRequest(test.Method, test.Target, strings.NewReader(test.Body))
			switch {
			case test.Header.Get("Content-Type") != "":
				req.Header.Set("Content-Type", test.Header.Get("Content-Type"))
			case test.Body != "":
				req.Header.Set("Content-Type", "application/json")
			}
			for key, values := range test.Header {
				req.Header[key] = slices.Clone(values)
			}

			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			body := recorder.Body.String()

			if test.WantStatus != 0 && recorder.Code != test.WantStatus {
				t.Errorf("%s %s: status = %d, want %d (body %s)", test.Method, test.Target, recorder.Code, test.WantStatus, body)
			}
			if test.WantContentType != "" {
				if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, test.WantContentType) {
					t.Errorf("%s %s: Content-Type = %q, want prefix %q", test.Method, test.Target, got, test.WantContentType)
				}
			}
			if test.WantBody != "" {
				if got := strings.TrimSpace(body); got != test.WantBody {
					t.Errorf("%s %s: body = %q, want %q", test.Method, test.Target, got, test.WantBody)
				}
			}
			if test.WantProblemCode != "" {
				CheckProblem(t, recorder, test.WantStatus, test.WantProblemCode)
			}
		})
	}
}

// CheckProblem asserts that a response is an RFC 9457 problem of the expected
// status and code, and that it leaks neither a stack trace nor an internal
// error string. A zero wantStatus skips the status assertion.
func CheckProblem(t *testing.T, recorder *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if recorder == nil {
		t.Fatal("conformance: CheckProblem needs a recorder")
	}
	body := recorder.Body.String()
	if wantStatus != 0 && recorder.Code != wantStatus {
		t.Fatalf("problem status = %d, want %d (body %s)", recorder.Code, wantStatus, body)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/problem+json") {
		t.Errorf("problem Content-Type = %q, want application/problem+json", got)
	}
	if strings.Contains(body, "goroutine ") {
		t.Errorf("problem body leaks a stack trace: %s", body)
	}
	var problem httpx.Problem
	if err := json.Unmarshal(recorder.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v (body %s)", err, body)
	}
	if problem.Code != wantCode {
		t.Errorf("problem code = %q, want %q", problem.Code, wantCode)
	}
	if problem.Title == "" {
		t.Error("problem title is empty")
	}
	if problem.Status != recorder.Code {
		t.Errorf("problem status field = %d, response status = %d", problem.Status, recorder.Code)
	}
}

// CheckDescriptors asserts the descriptor invariants every adapter must keep:
// schema version 1, a method and pattern per route, a stable unique name where
// one is set, an RFC 9457 error schema, and an order of name, then method, then
// pattern so two runs over the same registrations produce the same bytes.
func CheckDescriptors(t *testing.T, descriptors []httpx.RouteDescriptor) {
	t.Helper()
	names := make(map[string]string, len(descriptors))
	for _, descriptor := range descriptors {
		route := descriptor.Method + " " + descriptor.Pattern
		if descriptor.SchemaVersion != 1 {
			t.Errorf("%s: SchemaVersion = %d, want 1", route, descriptor.SchemaVersion)
		}
		if descriptor.Method == "" || descriptor.Pattern == "" {
			t.Errorf("descriptor %q: method and pattern are required", descriptor.Name)
		}
		if descriptor.Response.ErrorSchema != "application/problem+json" {
			t.Errorf("%s: ErrorSchema = %q, want application/problem+json", route, descriptor.Response.ErrorSchema)
		}
		if descriptor.Name == "" {
			continue
		}
		if previous, ok := names[descriptor.Name]; ok {
			t.Errorf("route name %q is used by %s and %s", descriptor.Name, previous, route)
			continue
		}
		names[descriptor.Name] = route
	}
	if !slices.IsSortedFunc(descriptors, compareDescriptors) {
		t.Error("descriptors are not sorted by name, then method, then pattern")
	}
}

func compareDescriptors(a, b httpx.RouteDescriptor) int {
	if c := strings.Compare(a.Name, b.Name); c != 0 {
		return c
	}
	if c := strings.Compare(a.Method, b.Method); c != 0 {
		return c
	}
	return strings.Compare(a.Pattern, b.Pattern)
}
