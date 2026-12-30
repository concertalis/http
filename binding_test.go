package httpx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/concertalis/validator"
)

type bindRequestDTO struct {
	ID    string   `path:"id"`
	Match string   `header:"If-Match"`
	Note  string   `json:"note"`
	Tags  []string `query:"tag"`
	Page  int      `query:"page"`
	Age   int      `json:"age"`
}

func TestFieldOfMapsPresenceToValidatorField(t *testing.T) {
	t.Parallel()

	bindings := Bindings{fields: map[string]Presence{
		"absent":  PresenceAbsent,
		"null":    PresenceNull,
		"present": PresencePresent,
		"zero":    PresencePresent,
	}}
	if got := FieldOf(bindings, "absent", "ignored"); got != validator.Absent[string]() {
		t.Errorf("absent field: got %+v, want absent", got)
	}
	if got := FieldOf(bindings, "missing", "ignored"); got != validator.Absent[string]() {
		t.Errorf("missing field: got %+v, want absent", got)
	}
	if got := FieldOf(bindings, "null", "ignored"); got != validator.Null[string]() {
		t.Errorf("null field: got %+v, want null", got)
	}
	if got := FieldOf(bindings, "present", "Ada"); got != validator.Present("Ada") {
		t.Errorf("present field: got %+v, want present Ada", got)
	}
	if got := FieldOf(bindings, "zero", ""); got != validator.Present("") || got.IsAbsent() {
		t.Errorf("present zero field: got %+v, want present empty value", got)
	}
}

func TestFieldOfWorksInRouteValidation(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[presenceRequest, presenceResponse]("/presence", func(_ context.Context, in presenceRequest) (presenceResponse, error) {
		return presenceResponse(in), nil
	}).Name("presence").ValidateWith(func(in presenceRequest, bindings Bindings) validator.Violations {
		return validator.Required[string]("name").Check(FieldOf(bindings, "name", in.Name))
	})
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	for _, test := range []struct {
		name   string
		body   string
		status int
	}{
		{name: "absent", body: `{}`, status: http.StatusUnprocessableEntity},
		{name: "null", body: `{"name":null}`, status: http.StatusUnprocessableEntity},
		{name: "present zero", body: `{"name":""}`, status: http.StatusOK},
		{name: "present value", body: `{"name":"Ada"}`, status: http.StatusOK},
	} {
		rec := serve(t, router, http.MethodPost, "/presence", test.body)
		if rec.Code != test.status {
			t.Errorf("%s: got status %d, want %d (body %s)", test.name, rec.Code, test.status, rec.Body.String())
		}
	}
}

type presenceRequest struct {
	Name string `json:"name"`
}

type presenceResponse struct {
	Name string `json:"name"`
}

type validatedRequest struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

func TestBodyCannotBindTransportFields(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post("/bind/{id...}", func(_ context.Context, in bindRequestDTO) (emptyResponse, error) {
		t.Errorf("handler unexpectedly ran with transport fields ID=%q, Page=%d, Match=%q", in.ID, in.Page, in.Match)
		return emptyResponse{}, nil
	})
	for _, tc := range []struct{ field, body string }{
		{"ID", `{"ID":"body"}`},
		{"Page", `{"Page":7}`},
		{"Match", `{"Match":"body"}`},
	} {
		rec := serve(t, router, http.MethodPost, "/bind/", tc.body)
		var problem Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusBadRequest || len(problem.Errors) != 1 ||
			problem.Errors[0].Field != tc.field || problem.Errors[0].Code != "UNKNOWN_FIELD" {
			t.Errorf("%s: got %d %s, want an unknown-field problem", tc.field, rec.Code, rec.Body)
		}
	}
}

func TestStrictJSONBody(t *testing.T) {
	t.Parallel()

	type item struct {
		Name string `json:"name"`
	}
	type input struct {
		Item item          `json:"item"`
		Wait time.Duration `json:"wait"`
		ID   int64         `json:"id,string"`
	}
	router := NewRouter(Config{})
	router.Post("/", func(_ context.Context, in input) (input, error) { return in, nil })
	router.Post("/slice", func(_ context.Context, in []item) ([]item, error) { return in, nil })
	router.Post("/map", func(_ context.Context, in map[string]item) (map[string]item, error) { return in, nil })

	for _, tc := range []struct{ name, path, body, field, code string }{
		{"case", "/", `{"ID":"7"}`, "ID", "UNKNOWN_FIELD"},
		{"duplicate", "/", `{"id":"7","id":null}`, "body", "INVALID_JSON"},
		{"nested duplicate", "/", `{"item":{"name":"first","name":"second"}}`, "body", "INVALID_JSON"},
		{"nested unknown", "/", `{"item":{"extra":1}}`, "item.extra", "UNKNOWN_FIELD"},
		{"non-JSON whitespace", "/", "\v{}", "body", "INVALID_JSON"},
		{"slice unknown", "/slice", `[{"extra":1}]`, "0.extra", "UNKNOWN_FIELD"},
		{"map unknown", "/map", `{"key":{"extra":1}}`, "key.extra", "UNKNOWN_FIELD"},
		{"slice trailing", "/slice", `[] []`, "body", "TRAILING_DATA"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := serve(t, router, http.MethodPost, tc.path, tc.body)
			var problem Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusBadRequest || problem.Code != "INVALID_REQUEST" ||
				len(problem.Errors) != 1 || problem.Errors[0].Field != tc.field || problem.Errors[0].Code != tc.code {
				t.Fatalf("got %d %s, want %s on %q", rec.Code, rec.Body, tc.code, tc.field)
			}
		})
	}
	rec := serve(t, router, http.MethodPost, "/", `{"id":"7","wait":10}`)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"item":{"name":""},"wait":10,"id":"7"}` {
		t.Fatalf("tag and duration: got %d %s", rec.Code, rec.Body)
	}
}

func TestJSONContentType(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post("/", func(context.Context, presenceRequest) (emptyResponse, error) { return emptyResponse{}, nil })
	for _, tc := range []struct {
		contentType, body string
		status            int
	}{
		{"", "{}", http.StatusUnsupportedMediaType},
		{"text/plain", "{}", http.StatusUnsupportedMediaType},
		{"application/json; charset=utf-8", "{}", http.StatusOK},
		{"application/vnd.example+json", "{}", http.StatusOK},
		{"", "", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		if tc.contentType != "" {
			req.Header.Set("Content-Type", tc.contentType)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("type %q, body %q: got %d, want %d", tc.contentType, tc.body, rec.Code, tc.status)
		}
	}
}

func TestUnknownFieldListIsBounded(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post("/", func(context.Context, presenceRequest) (emptyResponse, error) { return emptyResponse{}, nil })
	rec := unknownFieldsRequest(router, unknownFieldsBody(25, 0))
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusBadRequest || len(problem.Errors) != 20 || !strings.Contains(problem.Detail, "more") {
		t.Fatalf("got %d with %d entries and detail %q", rec.Code, len(problem.Errors), problem.Detail)
	}
}

func BenchmarkUnknownFieldsBody(b *testing.B) {
	router := NewRouter(Config{})
	router.Post("/", func(context.Context, presenceRequest) (emptyResponse, error) { return emptyResponse{}, nil })
	body := unknownFieldsBody(0, DefaultMaxBodyBytes-20)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	var size int
	for b.Loop() {
		size = unknownFieldsRequest(router, body).Body.Len()
	}
	b.ReportMetric(float64(size), "response-B")
}

func unknownFieldsBody(count, size int) string {
	var body strings.Builder
	body.WriteString(`{"_":0`)
	for i := 0; i < count || body.Len() < size; i++ {
		fmt.Fprintf(&body, `,"%x":0`, i)
	}
	body.WriteByte('}')
	return body.String()
}

func unknownFieldsRequest(router *Router, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestBindingReadsEverySource(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Patch[bindRequestDTO, bindRequestDTO]("/bind/{id}", func(_ context.Context, in bindRequestDTO) (bindRequestDTO, error) {
		return in, nil
	}).Name("bind")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	req := httptest.NewRequest(http.MethodPatch, "/bind/42?page=2&tag=a&tag=b", strings.NewReader(`{"note":"hi","age":7}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", "v1")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /bind/42 status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var got bindRequestDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.ID != "42" {
		t.Errorf("path source: got ID %q, want 42", got.ID)
	}
	if got.Page != 2 {
		t.Errorf("query source: got page %d, want 2", got.Page)
	}
	if !slices.Equal(got.Tags, []string{"a", "b"}) {
		t.Errorf("repeated query source: got %v, want [a b]", got.Tags)
	}
	if got.Match != "v1" {
		t.Errorf("header source: got %q, want v1", got.Match)
	}
	if got.Note != "hi" || got.Age != 7 {
		t.Errorf("body source: got note %q age %d", got.Note, got.Age)
	}
}

// bodyRouteCase registers one route of the given input shape so the same body
// limit behavior is checked through bindRequest's struct and non-struct paths.
type bodyRouteCase struct {
	register func(*Router)
	body     func(*testing.T, int) string
	name     string
}

func bodyRouteCases() []bodyRouteCase {
	return []bodyRouteCase{
		{
			name: "struct",
			register: func(router *Router) {
				router.Post[presenceRequest, presenceResponse]("/body", func(_ context.Context, in presenceRequest) (presenceResponse, error) {
					return presenceResponse(in), nil
				}).Name("body")
			},
			body: jsonObjectBody,
		},
		{
			name: "non-struct",
			register: func(router *Router) {
				router.Post[[]string, presenceResponse]("/body", func(_ context.Context, _ []string) (presenceResponse, error) {
					return presenceResponse{}, nil
				}).Name("body")
			},
			body: jsonArrayBody,
		},
	}
}

func jsonBodyOfSize(t *testing.T, size int, prefix, suffix string) string {
	t.Helper()
	if size < len(prefix)+len(suffix) {
		t.Fatalf("body size %d is smaller than the JSON wrapper", size)
	}
	return prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix
}

func jsonObjectBody(t *testing.T, size int) string {
	t.Helper()
	return jsonBodyOfSize(t, size, `{"name":"`, `"}`)
}

func jsonArrayBody(t *testing.T, size int) string {
	t.Helper()
	return jsonBodyOfSize(t, size, `["`, `"]`)
}

func bodyPreview(body string) string {
	const limit = 160
	if len(body) <= limit {
		return body
	}
	return body[:limit] + "...(truncated)"
}

func requireTooLargeProblem(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over-limit body status: got %d, want 413 (body %s)", rec.Code, bodyPreview(rec.Body.String()))
	}
	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("over-limit body content type: got %q", got)
	}
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v (body %s)", err, bodyPreview(rec.Body.String()))
	}
	if problem.Status != http.StatusRequestEntityTooLarge || problem.Code != "REQUEST_ENTITY_TOO_LARGE" {
		t.Errorf("over-limit body problem: got status %d code %q", problem.Status, problem.Code)
	}
}

func TestDefaultBodyLimitAppliesToStructAndNonStruct(t *testing.T) {
	t.Parallel()

	for _, test := range bodyRouteCases() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			router := NewRouter(Config{})
			test.register(router)
			if err := router.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}

			atLimit := test.body(t, DefaultMaxBodyBytes)
			rec := serve(t, router, http.MethodPost, "/body", atLimit)
			if rec.Code != http.StatusOK {
				t.Fatalf("body at default limit status: got %d, want 200 (body %s)", rec.Code, bodyPreview(rec.Body.String()))
			}

			overLimit := test.body(t, DefaultMaxBodyBytes+1)
			rec = serve(t, router, http.MethodPost, "/body", overLimit)
			requireTooLargeProblem(t, rec)
		})
	}
}

func TestNegativeMaxBodyBytesDisablesLimit(t *testing.T) {
	t.Parallel()

	for _, test := range bodyRouteCases() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			router := NewRouter(Config{MaxBodyBytes: -1})
			test.register(router)
			if err := router.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}

			large := test.body(t, 2*DefaultMaxBodyBytes)
			rec := serve(t, router, http.MethodPost, "/body", large)
			if rec.Code != http.StatusOK {
				t.Fatalf("body over default with negative MaxBodyBytes status: got %d, want 200 (body %s)", rec.Code, bodyPreview(rec.Body.String()))
			}
		})
	}
}

func TestPositiveMaxBodyBytesKeepsConfiguredLimit(t *testing.T) {
	t.Parallel()

	for _, test := range bodyRouteCases() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			router := NewRouter(Config{MaxBodyBytes: 32})
			test.register(router)
			if err := router.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}

			atLimit := test.body(t, 32)
			rec := serve(t, router, http.MethodPost, "/body", atLimit)
			if rec.Code != http.StatusOK {
				t.Fatalf("body at configured limit status: got %d, want 200 (body %s)", rec.Code, bodyPreview(rec.Body.String()))
			}

			overLimit := test.body(t, 33)
			rec = serve(t, router, http.MethodPost, "/body", overLimit)
			requireTooLargeProblem(t, rec)
		})
	}
}

// streamBodyReader hides the concrete reader type so httptest leaves the
// Content-Length unset, as it is for a chunked or streamed upload.
type streamBodyReader struct {
	reader io.Reader
}

func (r streamBodyReader) Read(p []byte) (int, error) {
	return r.reader.Read(p)
}

func TestStreamedBodyWithoutContentLengthIsLimited(t *testing.T) {
	t.Parallel()

	for _, test := range bodyRouteCases() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			router := NewRouter(Config{})
			test.register(router)
			if err := router.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}

			for _, tc := range []struct {
				name   string
				size   int
				status int
			}{
				{name: "at limit", size: DefaultMaxBodyBytes, status: http.StatusOK},
				{name: "over limit", size: DefaultMaxBodyBytes + 1, status: http.StatusRequestEntityTooLarge},
			} {
				req := httptest.NewRequest(http.MethodPost, "/body", streamBodyReader{reader: strings.NewReader(test.body(t, tc.size))})
				req.Header.Set("Content-Type", "application/json")
				if req.ContentLength >= 0 || req.Header.Get("Content-Length") != "" {
					t.Fatalf("%s: test setup carries Content-Length %d header %q", tc.name, req.ContentLength, req.Header.Get("Content-Length"))
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if tc.status == http.StatusRequestEntityTooLarge {
					requireTooLargeProblem(t, rec)
					continue
				}
				if rec.Code != tc.status {
					t.Fatalf("%s: streamed body status: got %d, want %d (body %s)", tc.name, rec.Code, tc.status, bodyPreview(rec.Body.String()))
				}
			}
		})
	}
}

func TestMaxBodyBytesConfigurationIsValid(t *testing.T) {
	t.Parallel()

	for _, limit := range []int64{-1, 0, DefaultMaxBodyBytes} {
		router := NewRouter(Config{MaxBodyBytes: limit})
		if err := router.Validate(); err != nil {
			t.Errorf("MaxBodyBytes %d: Validate: %v", limit, err)
		}
	}
}

func TestOversizeBodyReturnsProblem(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{MaxBodyBytes: 32})
	router.Post[presenceRequest, presenceResponse]("/body", func(_ context.Context, in presenceRequest) (presenceResponse, error) {
		return presenceResponse(in), nil
	}).Name("body")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/body", `{"name":"`+strings.Repeat("a", 64)+`"}`)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body status: got %d, want 413 (body %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("oversize body content type: got %q", got)
	}
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.Status != http.StatusRequestEntityTooLarge || problem.Code != "REQUEST_ENTITY_TOO_LARGE" {
		t.Errorf("oversize body problem: got status %d code %q", problem.Status, problem.Code)
	}
	if problem.Type != "about:blank" || problem.Title == "" {
		t.Errorf("problem document shape: got type %q title %q", problem.Type, problem.Title)
	}
	if len(problem.Errors) != 1 || problem.Errors[0].Field != "body" || problem.Errors[0].Code != "TOO_LARGE" {
		t.Errorf("oversize body field entries: got %+v", problem.Errors)
	}
}

func TestInvalidFieldNamesThePath(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[bindRequestDTO, bindRequestDTO]("/typed/{id}", func(_ context.Context, in bindRequestDTO) (bindRequestDTO, error) {
		return in, nil
	}).Name("typed")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/typed/7", `{"age":"not a number"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid field status: got %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.Code != "INVALID_REQUEST" {
		t.Errorf("invalid field problem code: got %q", problem.Code)
	}
	if len(problem.Errors) != 1 || problem.Errors[0].Field != "age" || problem.Errors[0].Code != "INVALID_TYPE" {
		t.Errorf("invalid field entries: got %+v", problem.Errors)
	}
}

func TestInvalidQueryValueNamesTheField(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[bindRequestDTO, bindRequestDTO]("/typed/{id}", func(_ context.Context, in bindRequestDTO) (bindRequestDTO, error) {
		return in, nil
	}).Name("typed")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	for _, tc := range []struct{ query, field string }{
		{"page=not-a-number", "page"},
		{"page=9223372036854775808", "page"},
		{"page=%zz", "query"},
	} {
		rec := serve(t, router, http.MethodGet, "/typed/7?"+tc.query, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400 (body %s)", tc.query, rec.Code, rec.Body)
			continue
		}
		var problem Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatal(err)
		}
		if len(problem.Errors) != 1 || problem.Errors[0].Field != tc.field || problem.Errors[0].Code != "INVALID_VALUE" {
			t.Errorf("%s: invalid query entries: got %+v", tc.query, problem.Errors)
		}
	}
}

func TestUnknownFieldsAreAllListed(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[presenceRequest, presenceResponse]("/body", func(_ context.Context, in presenceRequest) (presenceResponse, error) {
		return presenceResponse(in), nil
	}).Name("body")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/body", `{"name":"Ada","extra":1,"other":2}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown fields status: got %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	fields := make([]string, 0, len(problem.Errors))
	for _, entry := range problem.Errors {
		fields = append(fields, entry.Field)
	}
	if want := []string{"extra", "other"}; !slices.Equal(fields, want) {
		t.Errorf("unknown field entries: got %v, want %v", fields, want)
	}
}

func TestInvalidJSONIsAProblemWithoutInternals(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[presenceRequest, presenceResponse]("/body", func(_ context.Context, in presenceRequest) (presenceResponse, error) {
		return presenceResponse(in), nil
	}).Name("body")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/body", `{"name":`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON status: got %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "goroutine") || strings.Contains(body, "encoding/json") {
		t.Errorf("problem body leaked internal detail: %s", body)
	}
	var problem Problem
	if err := json.Unmarshal([]byte(body), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if len(problem.Errors) != 1 || problem.Errors[0].Code != "INVALID_JSON" {
		t.Errorf("invalid JSON entries: got %+v", problem.Errors)
	}
}

// TestValidationListsEveryFieldPath covers the second acceptance criterion: two
// failing constraints produce one entry per field path, not just the first.
func TestValidationListsEveryFieldPath(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[validatedRequest, presenceResponse]("/validated", func(_ context.Context, in validatedRequest) (presenceResponse, error) {
		return presenceResponse{Name: in.Name}, nil
	}).Name("validated").ValidateWith(func(in validatedRequest, _ Bindings) validator.Violations {
		var violations validator.Violations
		violations = append(violations, validator.Length[string]("name", 3, 64).Check(validator.Present(in.Name))...)
		violations = append(violations, validator.Required[string]("email").Check(validator.Absent[string]())...)
		return violations
	})

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/validated", `{"name":"Al"}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("validation status: got %d, want 422 (body %s)", rec.Code, rec.Body.String())
	}
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.Code != "VALIDATION_FAILED" {
		t.Errorf("validation problem code: got %q", problem.Code)
	}
	fields := make([]string, 0, len(problem.Errors))
	for _, entry := range problem.Errors {
		fields = append(fields, entry.Field)
	}
	if want := []string{"name", "email"}; !slices.Equal(fields, want) {
		t.Errorf("validation field paths: got %v, want %v", fields, want)
	}
	for _, entry := range problem.Errors {
		if entry.Code == "" {
			t.Errorf("validation entry has no stable code: %+v", entry)
		}
		if entry.Message == "" {
			t.Errorf("validation entry has no message key: %+v", entry)
		}
	}
}

// TestPresenceKeepsThreeFacts proves the binding seam distinguishes a missing
// field, an explicit null and a present zero before validator sees the value.
func TestPresenceKeepsThreeFacts(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[presenceRequest, presenceResponse]("/presence", func(_ context.Context, in presenceRequest) (presenceResponse, error) {
		return presenceResponse(in), nil
	}).Name("presence").ValidateWith(func(in presenceRequest, bindings Bindings) validator.Violations {
		field := validator.Present(in.Name)
		switch bindings.Presence("name") {
		case PresenceAbsent:
			field = validator.Absent[string]()
		case PresenceNull:
			field = validator.Null[string]()
		}
		return validator.Required[string]("name").Check(field)
	})

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	for _, test := range []struct {
		name   string
		body   string
		status int
	}{
		{name: "absent", body: `{}`, status: http.StatusUnprocessableEntity},
		{name: "null", body: `{"name":null}`, status: http.StatusUnprocessableEntity},
		{name: "present zero", body: `{"name":""}`, status: http.StatusOK},
	} {
		rec := serve(t, router, http.MethodPost, "/presence", test.body)
		if rec.Code != test.status {
			t.Errorf("%s: got status %d, want %d (body %s)", test.name, rec.Code, test.status, rec.Body.String())
		}
	}
}

func TestBindingsPresenceDefaultsToAbsent(t *testing.T) {
	t.Parallel()

	var bindings Bindings
	if got := bindings.Presence("name"); got != PresenceAbsent {
		t.Errorf("zero Bindings presence: got %s, want absent", got)
	}
	for _, test := range []struct {
		want     string
		presence Presence
	}{
		{presence: PresenceAbsent, want: "absent"},
		{presence: PresenceNull, want: "null"},
		{presence: PresencePresent, want: "present"},
		{presence: Presence(0), want: "unknown"},
	} {
		if got := test.presence.String(); got != test.want {
			t.Errorf("Presence(%d).String: got %q, want %q", test.presence, got, test.want)
		}
	}
}

func TestNullBodyFieldIsValidatedAsNull(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[presenceRequest, presenceResponse]("/body", func(_ context.Context, in presenceRequest) (presenceResponse, error) {
		return presenceResponse(in), nil
	}).Name("body").ValidateWith(func(in presenceRequest, bindings Bindings) validator.Violations {
		if bindings.Presence("name") != PresenceNull {
			t.Errorf("body presence: got %s, want null", bindings.Presence("name"))
		}
		return nil
	})

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if rec := serve(t, router, http.MethodPost, "/body", `{"name":null}`); rec.Code != http.StatusOK {
		t.Errorf("null field status: got %d, want 200", rec.Code)
	}
}

type uploadBindingRequest struct {
	File Upload
}

func TestMultipartBindingIsExplicitlyNotImplemented(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	route := router.Post[uploadBindingRequest, presenceResponse]("/upload", func(_ context.Context, in uploadBindingRequest) (presenceResponse, error) {
		return presenceResponse{Name: in.File.FileName}, nil
	}).Name("upload")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !slices.Contains(route.Descriptor().Request.Sources, SourceMultipart) {
		t.Errorf("upload descriptor sources: got %v, want multipart", route.Descriptor().Request.Sources)
	}

	rec := serve(t, router, http.MethodPost, "/upload", "")
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("multipart route status: got %d, want 501 (body %s)", rec.Code, rec.Body.String())
	}
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.Code != "NOT_IMPLEMENTED" {
		t.Errorf("multipart problem code: got %q", problem.Code)
	}
}

func TestValidateReportsMalformedJSONTags(t *testing.T) {
	t.Parallel()

	type nested struct {
		Name string `json:"-,"` //nolint:staticcheck // The malformed tag is the subject of the test.
	}
	type tree struct {
		Name string `json:"name,omitempty"`
		Kids []tree `json:"kids"`
	}
	for name, tc := range map[string]struct {
		register func(*Router)
		wantErr  bool
	}{
		"nested in a map": {wantErr: true, register: func(r *Router) {
			r.Post[struct{ Items map[string][]*nested }, emptyResponse]("/x", nil)
		}},
		"list input":     {wantErr: true, register: func(r *Router) { r.Post[[]nested, emptyResponse]("/x", nil) }},
		"recursive type": {register: func(r *Router) { r.Post[tree, emptyResponse]("/x", nil) }},
	} {
		t.Run(name, func(t *testing.T) {
			router := NewRouter(Config{})
			tc.register(router)
			if err := router.Validate(); strings.Contains(err.Error(), "malformed") != tc.wantErr {
				t.Errorf("Validate = %v, want a malformed tag error: %t", err, tc.wantErr)
			}
		})
	}
}
