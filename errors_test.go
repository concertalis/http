package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/concertalis/validator"
)

type testContextKey struct{}

type reportedError struct {
	cause    error
	ctxValue any
	route    RouteInfo
}

func TestOnErrorReportsServerErrorsWithRouteInfo(t *testing.T) {
	t.Parallel()

	const marker = "SECRET_CAUSE_MARKER_ONERROR"
	sentinel := errors.New(marker)
	problem := NewProblem(http.StatusServiceUnavailable, "UPSTREAM_DOWN", "Upstream unavailable").
		WithCause(sentinel)
	wrapped := fmt.Errorf("upstream call failed: %w", problem)

	var (
		mu       sync.Mutex
		reported []reportedError
	)
	cfg := Config{OnError: func(ctx context.Context, route RouteInfo, err error) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, reportedError{
			cause:    err,
			ctxValue: ctx.Value(testContextKey{}),
			route:    route,
		})
	}}
	router := NewRouter(cfg)
	cfg.OnError = nil

	router.Get[emptyRequest, emptyResponse]("/plain", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, sentinel
	}).Name("plain.fail")
	router.Get[emptyRequest, emptyResponse]("/upstream", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, wrapped
	}).Name("upstream.fail")
	router.Get[emptyRequest, emptyResponse]("/missing", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, NewProblem(http.StatusNotFound, "MISSING", "Missing")
	}).Name("missing.fail")
	router.Post[presenceRequest, presenceResponse]("/invalid", func(_ context.Context, in presenceRequest) (presenceResponse, error) {
		return presenceResponse(in), nil
	}).Name("invalid.fail").ValidateWith(func(_ presenceRequest, _ Bindings) validator.Violations {
		return validator.Required[string]("name").Check(validator.Absent[string]())
	})

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/plain", nil)
	req = req.WithContext(context.WithValue(req.Context(), testContextKey{}, "request-context"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("plain error status: got %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), marker) {
		t.Errorf("internal error body leaked the original error: %s", rec.Body.String())
	}

	rec = serve(t, router, http.MethodGet, "/upstream", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("wrapped problem status: got %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "UPSTREAM_DOWN") {
		t.Errorf("wrapped problem response did not carry the problem: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), marker) {
		t.Errorf("wrapped problem body leaked its cause: %s", rec.Body.String())
	}

	mu.Lock()
	got := append([]reportedError(nil), reported...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("OnError calls after 5xx responses: got %d, want 2 (%+v)", len(got), got)
	}
	if got[0].cause != sentinel { //nolint:errorlint // asserting the exact handler error identity.
		t.Errorf("plain OnError error: got %v, want the exact handler error", got[0].cause)
	}
	if got[0].route != (RouteInfo{Name: "plain.fail", Method: http.MethodGet, Pattern: "/plain"}) {
		t.Errorf("plain OnError route: got %+v", got[0].route)
	}
	if got[0].ctxValue != "request-context" {
		t.Errorf("plain OnError context value: got %v, want request-context", got[0].ctxValue)
	}
	if got[1].cause != wrapped { //nolint:errorlint // asserting the exact wrapped handler error identity.
		t.Errorf("wrapped OnError error: got %v, want the exact wrapped handler error", got[1].cause)
	}
	if !errors.Is(got[1].cause, sentinel) {
		t.Error("wrapped OnError error does not unwrap to the cause")
	}
	gotProblem, ok := errors.AsType[*Problem](got[1].cause)
	if !ok || gotProblem != problem {
		t.Errorf("wrapped OnError error does not expose the problem: %v", got[1].cause)
	}
	if got[1].route != (RouteInfo{Name: "upstream.fail", Method: http.MethodGet, Pattern: "/upstream"}) {
		t.Errorf("wrapped OnError route: got %+v", got[1].route)
	}

	rec = serve(t, router, http.MethodGet, "/missing", "")
	if rec.Code != http.StatusNotFound {
		t.Errorf("4xx problem status: got %d, want 404", rec.Code)
	}
	rec = serve(t, router, http.MethodPost, "/invalid", `{}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("4xx validation status: got %d, want 422 (body %s)", rec.Code, rec.Body.String())
	}
	rec = serve(t, router, http.MethodPost, "/invalid", `{`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("4xx binding status: got %d, want 400", rec.Code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 2 {
		t.Errorf("OnError ran for a 4xx response: got %d calls", len(reported))
	}
}

func TestOnErrorCoversNilHandlerAndEncodeFailure(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		reported []reportedError
	)
	router := NewRouter(Config{OnError: func(ctx context.Context, route RouteInfo, err error) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, reportedError{cause: err, route: route})
	}})
	router.Get[emptyRequest, emptyResponse]("/nil", nil).Name("nil.handler")
	router.Get[emptyRequest, float64]("/nan", func(context.Context, emptyRequest) (float64, error) {
		return math.NaN(), nil
	}).Name("nan.output").Status(http.StatusCreated)
	router.Get[emptyRequest, *JSONResponse]("/json-nan", func(context.Context, emptyRequest) (*JSONResponse, error) {
		response := JSON(http.StatusCreated, math.NaN())
		response.Header().Set("X-Should-Not-Run", "yes")
		return response, nil
	}).Name("nan.json")
	router.Get[emptyRequest, *JSONResponse]("/json-5xx", func(context.Context, emptyRequest) (*JSONResponse, error) {
		return JSON(http.StatusServiceUnavailable, map[string]string{"status": "overloaded"}), nil
	}).Name("explicit.5xx")

	_ = router.Validate()
	var jsonRec *httptest.ResponseRecorder
	for _, path := range []string{"/nil", "/nan", "/json-nan"} {
		rec := serve(t, router, http.MethodGet, path, "")
		if path == "/json-nan" {
			jsonRec = rec
		}
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("%s status: got %d, want 500 (body %s)", path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/problem+json") {
			t.Errorf("%s content type: got %q", path, got)
		}
		if !strings.Contains(rec.Body.String(), "INTERNAL_ERROR") {
			t.Errorf("%s body is not the internal problem: %s", path, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "NaN") {
			t.Errorf("%s body leaked the unencodable value: %s", path, rec.Body.String())
		}
	}
	if got := jsonRec.Header().Get("X-Should-Not-Run"); got != "" {
		t.Errorf("failed JSONResponse header leaked: got %q", got)
	}
	rec := serve(t, router, http.MethodGet, "/json-5xx", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("explicit 5xx status: got %d, want 503", rec.Code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 4 {
		t.Fatalf("OnError calls: got %d, want 4 (%+v)", len(reported), reported)
	}
	for _, call := range reported {
		if call.cause == nil {
			t.Errorf("%s: OnError received a nil error", call.route.Name)
		}
	}
	for _, want := range []RouteInfo{
		{Name: "nil.handler", Method: http.MethodGet, Pattern: "/nil"},
		{Name: "nan.output", Method: http.MethodGet, Pattern: "/nan"},
		{Name: "nan.json", Method: http.MethodGet, Pattern: "/json-nan"},
		{Name: "explicit.5xx", Method: http.MethodGet, Pattern: "/json-5xx"},
	} {
		found := false
		for _, call := range reported {
			if call.route == want {
				found = true
			}
		}
		if !found {
			t.Errorf("OnError did not receive route %+v; got %+v", want, reported)
		}
	}
}

func TestProblemCauseIsNeverFormattedOrSerialized(t *testing.T) {
	t.Parallel()

	const marker = "SECRET_CAUSE_MARKER_PROBLEM"
	cause := errors.New(marker)
	problem := NewProblem(http.StatusInternalServerError, "FAILED", "Failed").
		WithDetail("Safe detail.").
		WithCause(cause)

	if !errors.Is(problem, cause) {
		t.Error("Problem does not unwrap to its cause")
	}
	if got := errors.Unwrap(problem); got != cause { //nolint:errorlint // asserting the exact cause identity.
		t.Errorf("Problem.Unwrap: got %v, want the cause", got)
	}
	if strings.Contains(problem.Error(), marker) {
		t.Errorf("Problem.Error leaked the cause: %s", problem.Error())
	}
	encoded, err := json.Marshal(problem)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(encoded), marker) {
		t.Errorf("json.Marshal leaked the cause: %s", encoded)
	}
	rec := httptest.NewRecorder()
	if err := problem.WriteTo(rec); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	if strings.Contains(rec.Body.String(), marker) {
		t.Errorf("WriteTo body leaked the cause: %s", rec.Body.String())
	}
	for _, header := range rec.Header() {
		for _, value := range header {
			if strings.Contains(value, marker) {
				t.Errorf("WriteTo header leaked the cause: %s", value)
			}
		}
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, value := range []any{problem, *problem} {
			rendered := fmt.Sprintf(format, value)
			if strings.Contains(rendered, marker) {
				t.Errorf("fmt.Sprintf(%q) leaked the cause: %s", format, rendered)
			}
		}
	}
}

type startedFailureResponse struct {
	err error
}

func (r startedFailureResponse) StatusCode() int { return http.StatusOK }

func (r startedFailureResponse) Header() http.Header {
	return http.Header{"Content-Type": []string{"text/plain"}}
}

func (r startedFailureResponse) WriteTo(w http.ResponseWriter) error {
	copyHeaders(w.Header(), r.Header())
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("partial"))
	return r.err
}

type unstartedFailureResponse struct {
	err error
}

func (r unstartedFailureResponse) StatusCode() int { return http.StatusOK }

func (r unstartedFailureResponse) Header() http.Header {
	return http.Header{"X-Never": []string{"sent"}}
}

func (r unstartedFailureResponse) WriteTo(http.ResponseWriter) error {
	return r.err
}

type failingReader struct {
	err  error
	data []byte
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		return n, nil
	}
	return 0, r.err
}

type countingResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	wroteHeader bool
}

func (w *countingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *countingResponseWriter) WriteHeader(int) {
	w.wroteHeader = true
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	w.wroteHeader = true
	return w.body.Write(p)
}

func TestJSONResponseEncodesBeforeWriting(t *testing.T) {
	t.Parallel()

	writer := &countingResponseWriter{}
	err := JSON(http.StatusCreated, math.NaN()).WriteTo(writer)
	if err == nil {
		t.Fatal("JSONResponse.WriteTo with NaN: got nil error")
	}
	if writer.wroteHeader {
		t.Error("JSONResponse.WriteTo wrote a status before the encode failed")
	}
	if writer.body.Len() != 0 {
		t.Errorf("JSONResponse.WriteTo wrote a body after the encode failed: %q", writer.body.String())
	}
}

func TestResponseWriteToErrorsReportedWithoutSecondResponse(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("SECRET_CAUSE_MARKER_WRITE")

	var (
		mu       sync.Mutex
		reported []error
	)
	router := NewRouter(Config{OnError: func(_ context.Context, _ RouteInfo, err error) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, err)
	}})
	router.Get[emptyRequest, startedFailureResponse]("/started", func(context.Context, emptyRequest) (startedFailureResponse, error) {
		return startedFailureResponse{err: sentinel}, nil
	}).Name("started.fail")
	router.Get[emptyRequest, unstartedFailureResponse]("/unstarted", func(context.Context, emptyRequest) (unstartedFailureResponse, error) {
		return unstartedFailureResponse{err: sentinel}, nil
	}).Name("unstarted.fail")
	router.Get[emptyRequest, *StreamResponse]("/stream", func(context.Context, emptyRequest) (*StreamResponse, error) {
		return Stream(http.StatusOK, "text/plain", &failingReader{data: []byte("partial"), err: sentinel}), nil
	}).Name("stream.fail")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodGet, "/started", "")
	if rec.Code != http.StatusOK {
		t.Errorf("started WriteTo status: got %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "partial" {
		t.Errorf("started WriteTo body: got %q, want partial", got)
	}

	rec = serve(t, router, http.MethodGet, "/unstarted", "")
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("unstarted WriteTo status: got %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SECRET_CAUSE_MARKER_WRITE") {
		t.Errorf("unstarted WriteTo body leaked the error: %s", rec.Body.String())
	}
	if got := rec.Header().Get("X-Never"); got != "" {
		t.Errorf("unstarted WriteTo header leaked: got %q", got)
	}

	rec = serve(t, router, http.MethodGet, "/stream", "")
	if rec.Code != http.StatusOK {
		t.Errorf("stream WriteTo status: got %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "partial" {
		t.Errorf("stream WriteTo body: got %q, want partial", got)
	}
	if strings.Contains(rec.Body.String(), "INTERNAL_ERROR") {
		t.Errorf("stream WriteTo attempted a second response: %s", rec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 3 {
		t.Fatalf("OnError calls: got %d, want 3 (%v)", len(reported), reported)
	}
	for _, err := range reported {
		if !errors.Is(err, sentinel) {
			t.Errorf("OnError error: got %v, want the WriteTo error", err)
		}
	}
}

func TestTypedSuccessResponsesKeepTheirExactBytes(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get[emptyRequest, userResponse]("/user", func(context.Context, emptyRequest) (userResponse, error) {
		return userResponse{ID: "1", Name: "Ada"}, nil
	}).Name("user.get")
	router.Get[emptyRequest, *JSONResponse]("/json", func(context.Context, emptyRequest) (*JSONResponse, error) {
		return JSON(http.StatusCreated, map[string]bool{"ok": true}), nil
	}).Name("json.get")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := serve(t, router, http.MethodGet, "/user", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("typed success status: got %d, want 200", rec.Code)
	}
	if got, want := rec.Body.String(), "{\"id\":\"1\",\"name\":\"Ada\"}\n"; got != want {
		t.Errorf("typed success body: got %q, want %q", got, want)
	}

	rec = serve(t, router, http.MethodGet, "/json", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("JSON success status: got %d, want 201", rec.Code)
	}
	if got, want := rec.Body.String(), "{\"ok\":true}\n"; got != want {
		t.Errorf("JSON success body: got %q, want %q", got, want)
	}
}
