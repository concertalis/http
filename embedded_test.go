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

// EmbAddress is an exported embedded type used to test promoted fields and
// lazy pointer allocation.
type EmbAddress struct {
	Street string `json:"street"`
	City   string `json:"city"`
}

// EmbChainMid is an exported middle embedded pointer used to test a chain of
// promoted fields.
type EmbChainMid struct {
	*EmbAddress
}

// EmbCustomJSON is an embedded type with its own JSON decoder.
type EmbCustomJSON struct {
	Street string `json:"street"`
	called bool
}

func (a *EmbCustomJSON) UnmarshalJSON(data []byte) error {
	var raw struct {
		Street string `json:"street"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	a.Street = raw.Street
	a.called = true
	return nil
}

// EmbCustomText is an embedded type with its own text decoder.
type EmbCustomText struct {
	Value  string `json:"value"`
	called bool
}

func (c *EmbCustomText) UnmarshalText(text []byte) error {
	c.Value = string(text)
	c.called = true
	return nil
}

func embBindThroughRouter[T any](t *testing.T, body string) (T, int, string) {
	t.Helper()

	var got T
	called := false
	router := NewRouter(Config{})
	router.Post[T, emptyResponse]("/embedded-body", func(_ context.Context, in T) (emptyResponse, error) {
		got = in
		called = true
		return emptyResponse{}, nil
	}).Name("embedded.body")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/embedded-body", body)
	if rec.Code == http.StatusOK && !called {
		t.Fatal("handler was not called")
	}
	return got, rec.Code, rec.Body.String()
}

func embCompareBodyWithEncodingJSON[T any](t *testing.T, body string) {
	t.Helper()

	var want T
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&want)
	if err == nil {
		var trailing any
		if trailingErr := decoder.Decode(&trailing); !errors.Is(trailingErr, io.EOF) {
			err = errors.New("trailing data")
		}
	}

	got, status, problemBody := embBindThroughRouter[T](t, body)
	if err != nil {
		if status == http.StatusOK {
			t.Fatalf("encoding/json rejected %q (%v), httpx accepted as %+v", body, err, got)
		}
		if status != http.StatusBadRequest {
			t.Fatalf("httpx rejected %q with status %d, want 400 (body %s)", body, status, problemBody)
		}
		return
	}
	if status != http.StatusOK {
		t.Fatalf("encoding/json accepted %q, httpx returned status %d (body %s)", body, status, problemBody)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded %q mismatch:\n httpx: %+v\n json:  %+v", body, got, want)
	}
}

type embPlain struct {
	Name string `json:"name"`
	Age  int    `json:"age"`
}

type embValueInner struct {
	Street string `json:"street"`
	City   string `json:"city"`
}

type embValueOuter struct {
	embValueInner
	Name string `json:"name"`
}

type embPointerOuter struct {
	*EmbAddress
	Name string `json:"name"`
}

type embChainOuter struct {
	*EmbChainMid
	Name string `json:"name"`
}

type embNamedOuter struct {
	EmbAddress `json:"address"`
	Name       string `json:"name"`
}

type embHiddenValueInner struct {
	City string `json:"city"`
}

type embHiddenValueOuter struct {
	embHiddenValueInner
	Name string `json:"name"`
}

type embHiddenPointerInner struct {
	City string `json:"city"`
}

type embHiddenPointerOuter struct {
	*embHiddenPointerInner
	Name string `json:"name"`
}

type embShadowInner struct {
	Shadow string `json:"shadow"`
	Only   string `json:"only"`
}

type embShadowOuter struct {
	embShadowInner
	Shadow string `json:"shadow"`
	Name   string `json:"name"`
}

type embDeepLeaf struct {
	Name string `json:"name"`
	Deep string `json:"deep"`
}

type embDeepMid struct {
	embDeepLeaf
	Mid string `json:"mid"`
}

type embDeepOuter struct {
	embDeepMid
	Name string `json:"name"`
}

type embTaggedInner struct {
	Choice string `json:"Choice"`
}

type embUntaggedInner struct {
	Choice string
}

type embTagConflict struct {
	embTaggedInner
	embUntaggedInner
}

type embDiamondLeaf struct {
	Leaf string `json:"leaf"`
}

type embDiamondLeft struct {
	embDiamondLeaf
}

type embDiamondRight struct {
	embDiamondLeaf
}

type embDiamond struct {
	embDiamondLeft
	embDiamondRight
}

type embInvalidTagInner struct {
	Weird string `json:"bad@name"`
}

type embInvalidTagOuter struct {
	embInvalidTagInner
	Name string `json:"name"`
}

type embSelf struct {
	*embSelf
	Name string `json:"name"`
}

type embCustomJSONOuter struct {
	Name string `json:"name"`
	EmbCustomJSON
}

type embCustomJSONPointerOuter struct {
	*EmbCustomJSON
	Name string `json:"name"`
}

type embCustomTextOuter struct {
	Name string `json:"name"`
	EmbCustomText
}

func TestEmbeddedBodyBindingMatchesEncodingJSON(t *testing.T) {
	t.Parallel()

	cases := []struct {
		check func(*testing.T, string)
		name  string
		body  string
	}{
		{name: "plain struct", body: `{"name":"Ada","age":3}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embPlain](t, body)
		}},
		{name: "embedded value flattened", body: `{"street":"s","city":"c","name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embValueOuter](t, body)
		}},
		{name: "embedded value rejects type wrapper", body: `{"embValueInner":{"street":"s"},"name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embValueOuter](t, body)
		}},
		{name: "embedded value partial", body: `{"city":"c","name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embValueOuter](t, body)
		}},
		{name: "embedded pointer absent", body: `{"name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embPointerOuter](t, body)
		}},
		{name: "embedded pointer present", body: `{"street":"s"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embPointerOuter](t, body)
		}},
		{name: "embedded pointer null field", body: `{"street":null}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embPointerOuter](t, body)
		}},
		{name: "embedded pointer rejects type wrapper", body: `{"EmbAddress":{"street":"s"},"name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embPointerOuter](t, body)
		}},
		{name: "embedded pointer chain absent", body: `{"name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embChainOuter](t, body)
		}},
		{name: "embedded pointer chain present", body: `{"street":"s"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embChainOuter](t, body)
		}},
		{name: "embedded with json name nested", body: `{"address":{"street":"s","city":"c"},"name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embNamedOuter](t, body)
		}},
		{name: "embedded with json name rejects flattened", body: `{"street":"s","name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embNamedOuter](t, body)
		}},
		{name: "unexported embedded value", body: `{"city":"c","name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embHiddenValueOuter](t, body)
		}},
		{name: "unexported embedded pointer absent", body: `{"name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embHiddenPointerOuter](t, body)
		}},
		{name: "unexported embedded pointer present", body: `{"city":"c"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embHiddenPointerOuter](t, body)
		}},
		{name: "outer shadows embedded", body: `{"shadow":"outer","only":"o","name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embShadowOuter](t, body)
		}},
		{name: "deep field dominated", body: `{"name":"outer","deep":"d","mid":"m"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embDeepOuter](t, body)
		}},
		{name: "tagged field wins at same depth", body: `{"Choice":"from-tag"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embTagConflict](t, body)
		}},
		{name: "diamond field rejected", body: `{"leaf":"x"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embDiamond](t, body)
		}},
		{name: "invalid tag name falls back", body: `{"Weird":"w","name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embInvalidTagOuter](t, body)
		}},
		{name: "case must match", body: `{"STREET":"s","Name":"n"}`, check: func(t *testing.T, body string) {
			_, status, response := embBindThroughRouter[embValueOuter](t, body)
			if status != http.StatusBadRequest {
				t.Fatalf("got %d %s, want 400 for wrong-case fields", status, response)
			}
		}},
		{name: "self embedding absent pointer", body: `{"name":"n"}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embSelf](t, body)
			got, status, problemBody := embBindThroughRouter[embSelf](t, body)
			if status != http.StatusOK {
				t.Fatalf("status: got %d, want 200 (body %s)", status, problemBody)
			}
			if got.embSelf != nil {
				t.Errorf("self embedded pointer allocated without its fields: %+v", got.embSelf)
			}
			if got.Name != "n" {
				t.Errorf("name: got %q, want n", got.Name)
			}
		}},
		{name: "self embedding rejects type wrapper", body: `{"embSelf":{"name":"n"}}`, check: func(t *testing.T, body string) {
			embCompareBodyWithEncodingJSON[embSelf](t, body)
		}},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			test.check(t, test.body)
		})
	}
}

func TestEmbeddedCustomDecodersStayOneValue(t *testing.T) {
	t.Parallel()

	t.Run("json", func(t *testing.T) {
		t.Parallel()

		got, status, problemBody := embBindThroughRouter[embCustomJSONOuter](t, `{"EmbCustomJSON":{"street":"s"},"name":"n"}`)
		if status != http.StatusOK {
			t.Fatalf("status: got %d, want 200 (body %s)", status, problemBody)
		}
		if !got.called || got.Street != "s" {
			t.Errorf("embedded UnmarshalJSON did not decode the value: %+v", got.EmbCustomJSON)
		}
		if got.Name != "n" {
			t.Errorf("outer field: got %q, want n", got.Name)
		}

		if _, flattenedStatus, flattenedBody := embBindThroughRouter[embCustomJSONOuter](t, `{"street":"s","name":"n"}`); flattenedStatus != http.StatusBadRequest {
			t.Errorf("flattened key status: got %d, want 400 (body %s)", flattenedStatus, flattenedBody)
		}

		absent, status, problemBody := embBindThroughRouter[embCustomJSONPointerOuter](t, `{"name":"n"}`)
		if status != http.StatusOK {
			t.Fatalf("pointer absent status: got %d, want 200 (body %s)", status, problemBody)
		}
		if absent.EmbCustomJSON != nil {
			t.Errorf("embedded pointer allocated without its field: %+v", absent.EmbCustomJSON)
		}

		present, status, problemBody := embBindThroughRouter[embCustomJSONPointerOuter](t, `{"EmbCustomJSON":{"street":"s"},"name":"n"}`)
		if status != http.StatusOK {
			t.Fatalf("pointer present status: got %d, want 200 (body %s)", status, problemBody)
		}
		if present.EmbCustomJSON == nil || !present.called || present.Street != "s" {
			t.Errorf("embedded pointer custom value: %+v", present.EmbCustomJSON)
		}
	})

	t.Run("text", func(t *testing.T) {
		t.Parallel()

		got, status, problemBody := embBindThroughRouter[embCustomTextOuter](t, `{"EmbCustomText":"hello","name":"n"}`)
		if status != http.StatusOK {
			t.Fatalf("status: got %d, want 200 (body %s)", status, problemBody)
		}
		if !got.called || got.Value != "hello" {
			t.Errorf("embedded UnmarshalText did not decode the value: %+v", got.EmbCustomText)
		}
		if got.Name != "n" {
			t.Errorf("outer field: got %q, want n", got.Name)
		}
		if _, status, problemBody := embBindThroughRouter[embCustomTextOuter](t, `{"value":"hello","name":"n"}`); status != http.StatusBadRequest {
			t.Errorf("flattened text field status: got %d, want 400 (body %s)", status, problemBody)
		}
	})
}

type embPaging struct {
	Page  int `query:"page"`
	Limit int `query:"limit"`
}

type embTenant struct {
	Tenant string `path:"tenant"`
}

type embTracing struct {
	RequestID string `header:"X-Request-ID"`
}

type embBody struct {
	Note string `json:"note"`
}

type embEverySourceRequest struct {
	embTenant
	embTracing
	embBody
	Name string `json:"name"`
	embPaging
}

func TestEmbeddedFieldsBindEverySource(t *testing.T) {
	t.Parallel()

	var (
		got    embEverySourceRequest
		seen   Bindings
		called bool
	)
	router := NewRouter(Config{})
	route := router.Post[embEverySourceRequest, emptyResponse]("/org/{tenant}/items", func(_ context.Context, in embEverySourceRequest) (emptyResponse, error) {
		got = in
		called = true
		return emptyResponse{}, nil
	}).Name("embedded.sources").ValidateWith(func(_ embEverySourceRequest, bindings Bindings) validator.Violations {
		seen = bindings
		return nil
	})
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	descriptor := route.Descriptor()
	if !slices.Equal(descriptor.Request.Sources, []Source{SourcePath, SourceQuery, SourceHeader, SourceBody}) {
		t.Errorf("embedded request sources: got %v, want [path query header body]", descriptor.Request.Sources)
	}
	if !slices.Equal(descriptor.Request.ContentTypes, []string{"application/json"}) {
		t.Errorf("embedded request content types: got %v, want [application/json]", descriptor.Request.ContentTypes)
	}

	req := httptest.NewRequest(http.MethodPost, "/org/acme/items?page=2&limit=10", strings.NewReader(`{"note":"hi","name":"Ada"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", "req-1")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("handler was not called")
	}
	if got.Tenant != "acme" || got.Page != 2 || got.Limit != 10 || got.RequestID != "req-1" || got.Note != "hi" || got.Name != "Ada" {
		t.Errorf("embedded sources bound: got %+v", got)
	}
	for _, name := range []string{"tenant", "page", "limit", "X-Request-ID", "note", "name"} {
		if presence := seen.Presence(name); presence != PresencePresent {
			t.Errorf("presence %q: got %s, want present", name, presence)
		}
	}
}

// EmbPointerOptions is an exported embedded pointer type bound from query and
// header fields.
type EmbPointerOptions struct {
	Trace string `header:"X-Trace"`
	Page  int    `query:"page"`
}

type embPointerOptionsRequest struct {
	*EmbPointerOptions
	Name string `json:"name"`
}

// EmbPointerPathOptions is an exported embedded pointer type bound from a path
// field.
type EmbPointerPathOptions struct {
	Tenant string `path:"tenant"`
}

type embPointerPathRequest struct {
	*EmbPointerPathOptions
	Name string `json:"name"`
}

func TestEmbeddedPointersAllocateOnlyForPresentFields(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[embPointerOptionsRequest, emptyResponse]("/embedded-pointer", func(context.Context, embPointerOptionsRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("embedded.pointer")
	router.Get[embPointerPathRequest, emptyResponse]("/embedded-path/{tenant}", func(context.Context, embPointerPathRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("embedded.path")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	var got embPointerOptionsRequest
	captureRouter := NewRouter(Config{})
	captureRouter.Get[embPointerOptionsRequest, emptyResponse]("/embedded-pointer", func(_ context.Context, in embPointerOptionsRequest) (emptyResponse, error) {
		got = in
		return emptyResponse{}, nil
	}).Name("embedded.pointer.capture")
	if err := captureRouter.Validate(); err != nil {
		t.Fatalf("Validate capture: %v", err)
	}

	got = embPointerOptionsRequest{}
	rec := serve(t, captureRouter, http.MethodGet, "/embedded-pointer?name=Ada", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("absent status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got.EmbPointerOptions != nil {
		t.Errorf("pointer allocated when query and header absent: %+v", got.EmbPointerOptions)
	}

	rec = serve(t, captureRouter, http.MethodGet, "/embedded-pointer?name=Ada&page=2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("query status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got.EmbPointerOptions == nil || got.Page != 2 || got.Trace != "" {
		t.Errorf("query pointer: got %+v", got.EmbPointerOptions)
	}

	got = embPointerOptionsRequest{}
	req := httptest.NewRequest(http.MethodGet, "/embedded-pointer?name=Ada", nil)
	req.Header.Set("X-Trace", "trace-1")
	rec = httptest.NewRecorder()
	captureRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("header status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got.EmbPointerOptions == nil || got.Trace != "trace-1" || got.Page != 0 {
		t.Errorf("header pointer: got %+v", got.EmbPointerOptions)
	}

	var pathGot embPointerPathRequest
	pathRouter := NewRouter(Config{})
	pathRouter.Get[embPointerPathRequest, emptyResponse]("/embedded-path/{tenant}", func(_ context.Context, in embPointerPathRequest) (emptyResponse, error) {
		pathGot = in
		return emptyResponse{}, nil
	}).Name("embedded.path.capture")
	if err := pathRouter.Validate(); err != nil {
		t.Fatalf("Validate path capture: %v", err)
	}
	rec = serve(t, pathRouter, http.MethodGet, "/embedded-path/acme?name=Ada", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("path status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if pathGot.EmbPointerPathOptions == nil || pathGot.Tenant != "acme" {
		t.Errorf("path pointer: got %+v", pathGot.EmbPointerPathOptions)
	}
}

type embHiddenQueryOptions struct {
	Page int `query:"page"`
}

type embHiddenPointerRequest struct {
	*embHiddenPointerInner
	*embHiddenQueryOptions
	Name string `json:"name"`
}

type embPresenceRequest struct {
	*EmbAddress
	Name string `json:"name"`
}

func TestEmbeddedUnexportedPointersNeverPanic(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[embHiddenPointerRequest, emptyResponse]("/embedded-hidden", func(context.Context, embHiddenPointerRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("embedded.hidden")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/embedded-hidden", `{"name":"n"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("absent status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	for _, target := range []string{"/embedded-hidden", "/embedded-hidden?page=2"} {
		rec = serve(t, router, http.MethodPost, target, `{"city":"c"}`)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s city status: got %d, want 400 (body %s)", target, rec.Code, rec.Body.String())
		}
	}
	rec = serve(t, router, http.MethodPost, "/embedded-hidden?page=2", `{"name":"n"}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("query through unexported pointer status: got %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestEmbeddedPointerPresenceAndLazyAllocation(t *testing.T) {
	t.Parallel()

	var (
		got  embPresenceRequest
		seen Bindings
	)
	router := NewRouter(Config{})
	router.Post[embPresenceRequest, emptyResponse]("/embedded-presence", func(_ context.Context, in embPresenceRequest) (emptyResponse, error) {
		got = in
		return emptyResponse{}, nil
	}).Name("embedded.presence").ValidateWith(func(_ embPresenceRequest, bindings Bindings) validator.Violations {
		seen = bindings
		return nil
	})
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/embedded-presence", `{"name":"n"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("absent status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got.EmbAddress != nil {
		t.Errorf("pointer allocated when none of its fields present: %+v", got.EmbAddress)
	}
	if seen.Presence("street") != PresenceAbsent || seen.Presence("name") != PresencePresent {
		t.Errorf("absent presence: street=%s name=%s", seen.Presence("street"), seen.Presence("name"))
	}

	got = embPresenceRequest{}
	seen = Bindings{}
	rec = serve(t, router, http.MethodPost, "/embedded-presence", `{"street":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("null status: got %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got.EmbAddress == nil {
		t.Error("pointer not allocated for a present promoted field with null value")
	}
	if seen.Presence("street") != PresenceNull || seen.Presence("name") != PresenceAbsent {
		t.Errorf("null presence: street=%s name=%s", seen.Presence("street"), seen.Presence("name"))
	}
}

func TestEmbeddedUnknownFieldsListOnlyUnknown(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Post[embValueOuter, emptyResponse]("/embedded-unknown", func(context.Context, embValueOuter) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("embedded.unknown")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodPost, "/embedded-unknown", `{"street":"s","name":"n","extra":1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status: got %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	var problem Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	fields := make([]string, 0, len(problem.Errors))
	for _, entry := range problem.Errors {
		fields = append(fields, entry.Field)
	}
	if !slices.Equal(fields, []string{"extra"}) {
		t.Errorf("unknown field entries: got %v, want [extra]", fields)
	}

	rec = serve(t, router, http.MethodPost, "/embedded-unknown", `{"embValueInner":{"street":"s"},"name":"n"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("wrapper status: got %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	problem = Problem{}
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode wrapper problem: %v", err)
	}
	if len(problem.Errors) != 1 || problem.Errors[0].Field != "embValueInner" || problem.Errors[0].Code != "UNKNOWN_FIELD" {
		t.Errorf("wrapper entries: got %+v", problem.Errors)
	}
}

type embUploadShared struct {
	File Upload
}

type embUploadRequest struct {
	Name string `json:"name"`
	embUploadShared
}

func TestEmbeddedDescriptorSourcesIncludeMultipart(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	route := router.Post[embUploadRequest, emptyResponse]("/embedded-upload", func(context.Context, embUploadRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("embedded.upload")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	descriptor := route.Descriptor()
	if !slices.Equal(descriptor.Request.Sources, []Source{SourceBody, SourceMultipart}) {
		t.Errorf("embedded upload sources: got %v, want [body multipart]", descriptor.Request.Sources)
	}
	if !slices.Equal(descriptor.Request.ContentTypes, []string{"multipart/form-data"}) {
		t.Errorf("embedded upload content types: got %v, want [multipart/form-data]", descriptor.Request.ContentTypes)
	}
	rec := serve(t, router, http.MethodPost, "/embedded-upload", `{"name":"n"}`)
	if rec.Code != http.StatusNotImplemented {
		t.Errorf("embedded upload binding status: got %d, want 501 (body %s)", rec.Code, rec.Body.String())
	}
}
