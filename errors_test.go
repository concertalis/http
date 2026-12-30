package httpx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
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
	if err := problem.WriteTo(t.Context(), rec); err != nil {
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
	problem = problem.WithFieldProblems(FieldProblem{
		Field:   "name",
		Message: "users.invalid",
		Code:    "INVALID",
		Detail:  "private field detail",
	})
	for _, value := range []any{problem, *problem} {
		if got := fmt.Sprintf("%+v", value); got != problem.Error() {
			t.Errorf("fmt.Sprintf(%%+v) = %q, want %q", got, problem.Error())
		}
		if got := fmt.Sprintf("%+v", value); strings.Contains(got, "Safe detail.") || strings.Contains(got, "private field detail") {
			t.Errorf("fmt.Sprintf(%%+v) leaked detail or field problems: %s", got)
		}
	}
}

func TestProblemBuildersCopy(t *testing.T) {
	t.Parallel()

	base := NewProblem(http.StatusBadRequest, "EXAMPLE", "Example")
	base.Errors = make([]FieldProblem, 1, 2)
	base.Errors[0].Field = "original"
	cause := errors.New("cause")
	first := base.WithFieldProblems(FieldProblem{Field: "first"})
	second := base.WithFieldProblems(FieldProblem{Field: "second"})
	detailed := base.WithDetail("new detail")
	caused := base.WithCause(cause)
	detailed.Errors[0].Field, caused.Errors[0].Field = "detail copy", "cause copy"
	if base.Detail != "" || base.Unwrap() != nil || len(base.Errors) != 1 || base.Errors[0].Field != "original" {
		t.Fatalf("original problem was changed: %+v", base.Errors)
	}
	if first.Errors[1].Field != "first" || second.Errors[1].Field != "second" ||
		detailed.Detail != "new detail" || !errors.Is(caused, cause) {
		t.Fatal("copy lost its own field, detail, or cause")
	}
}

func TestTypedNilProblemAndResponseReturn500(t *testing.T) {
	t.Parallel()

	var reports int
	router := NewRouter(Config{OnError: func(context.Context, RouteInfo, error) { reports++ }})
	router.Get("/problem", func(context.Context, emptyRequest) (string, error) {
		var problem *Problem
		return "", problem
	})
	router.Get("/response", func(context.Context, emptyRequest) (Response, error) {
		var response *JSONResponse
		return response, nil
	})
	for _, path := range []string{"/problem", "/response"} {
		rec := serve(t, router, http.MethodGet, path, "")
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "INTERNAL_ERROR") {
			t.Errorf("%s: got %d %s, want an internal error", path, rec.Code, rec.Body)
		}
	}
	if reports != 2 {
		t.Errorf("got %d reports, want 2", reports)
	}
}

type earlyHintsFailure struct{ unstartedFailureResponse }

func (r earlyHintsFailure) WriteTo(_ context.Context, w http.ResponseWriter) error {
	w.WriteHeader(http.StatusEarlyHints)
	return r.err
}

func TestEarlyHintsDoNotCommitFinalResponse(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get("/", func(context.Context, emptyRequest) (earlyHintsFailure, error) {
		return earlyHintsFailure{unstartedFailureResponse{err: errors.New("render failed")}}, nil
	})
	server := httptest.NewTestServer(t, router)
	resp, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("got %d after 103, want 500", resp.StatusCode)
	}
}

type startedFailureResponse struct {
	err error
}

func (r startedFailureResponse) StatusCode() int { return http.StatusOK }

func (r startedFailureResponse) Header() http.Header {
	return http.Header{"Content-Type": []string{"text/plain"}}
}

func (r startedFailureResponse) WriteTo(_ context.Context, w http.ResponseWriter) error {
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

func (r unstartedFailureResponse) WriteTo(context.Context, http.ResponseWriter) error {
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
	err := JSON(http.StatusCreated, math.NaN()).WriteTo(t.Context(), writer)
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
		return Stream(http.StatusOK, "text/plain", &failingReader{data: bytes.Repeat([]byte("a"), 8192), err: sentinel}), nil
	}).Name("stream.fail")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	rec := httptest.NewRecorder()
	requireResponseAbort(t, func() {
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/started", nil))
	})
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

	server := httptest.NewTestServer(t, router)
	resp, err := server.Client().Get(server.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	partial, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || len(partial) == 0 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("stream client got status %d, %d bytes, error %v; want a partial 200 and unexpected EOF", resp.StatusCode, len(partial), err)
	}
	if bytes.Contains(partial, []byte("INTERNAL_ERROR")) {
		t.Error("stream attempted to write a second response")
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

func TestNoContentAndNotModifiedSendNoBodyAndNoError(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		reported []error
	)
	router := NewRouter(Config{OnError: func(_ context.Context, _ RouteInfo, err error) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, err)
	}})
	router.Get[emptyRequest, emptyResponse]("/typed-204", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("typed.204").Status(http.StatusNoContent)
	router.Get[emptyRequest, emptyResponse]("/typed-304", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, nil
	}).Name("typed.304").Status(http.StatusNotModified)
	router.Get[emptyRequest, *JSONResponse]("/json-204", func(context.Context, emptyRequest) (*JSONResponse, error) {
		return JSON(http.StatusNoContent, map[string]string{"hidden": "body"}), nil
	}).Name("json.204")
	router.Get[emptyRequest, *JSONResponse]("/json-304", func(context.Context, emptyRequest) (*JSONResponse, error) {
		return JSON(http.StatusNotModified, map[string]string{"hidden": "body"}), nil
	}).Name("json.304")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	server := httptest.NewServer(router)
	defer server.Close()

	for _, test := range []struct {
		path string
		want int
	}{
		{path: "/typed-204", want: http.StatusNoContent},
		{path: "/typed-304", want: http.StatusNotModified},
		{path: "/json-204", want: http.StatusNoContent},
		{path: "/json-304", want: http.StatusNotModified},
	} {
		response, err := http.Get(server.URL + test.path)
		if err != nil {
			t.Fatalf("GET %s: %v", test.path, err)
		}
		body, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			t.Fatalf("read %s: %v", test.path, readErr)
		}
		if response.StatusCode != test.want {
			t.Errorf("%s status: got %d, want %d", test.path, response.StatusCode, test.want)
		}
		if len(body) != 0 {
			t.Errorf("%s body: got %q, want empty", test.path, body)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 0 {
		t.Errorf("OnError ran for a bodyless success: got %v", reported)
	}
}

type hijackResponse struct {
	err error
}

func (r hijackResponse) StatusCode() int { return http.StatusSwitchingProtocols }

func (r hijackResponse) Header() http.Header { return http.Header{} }

func (r hijackResponse) WriteTo(_ context.Context, w http.ResponseWriter) error {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return errors.New("response writer does not support hijacking")
	}
	if _, _, err := hijacker.Hijack(); err != nil {
		return err
	}
	return r.err
}

type hijackWriter struct {
	*countingResponseWriter
	hijacked bool
}

func newHijackWriter() *hijackWriter {
	return &hijackWriter{countingResponseWriter: &countingResponseWriter{}}
}

func (w *hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	return nil, nil, nil
}

type readerFromResponse struct {
	body string
}

func (r readerFromResponse) StatusCode() int { return http.StatusOK }

func (r readerFromResponse) Header() http.Header { return http.Header{} }

func (r readerFromResponse) WriteTo(_ context.Context, w http.ResponseWriter) error {
	reader := io.LimitReader(strings.NewReader(r.body), int64(len(r.body)))
	_, err := io.Copy(w, reader)
	return err
}

type readerFromWriter struct {
	*countingResponseWriter
	readFromCalls int
}

func newReaderFromWriter() *readerFromWriter {
	return &readerFromWriter{countingResponseWriter: &countingResponseWriter{}}
}

func (w *readerFromWriter) ReadFrom(r io.Reader) (int64, error) {
	w.readFromCalls++
	w.wroteHeader = true
	return io.Copy(&w.body, r)
}

func TestResponseTrackerForwardsHijackAndReaderFrom(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("write after hijack")
	var (
		mu       sync.Mutex
		reported []error
	)
	router := NewRouter(Config{OnError: func(_ context.Context, _ RouteInfo, err error) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, err)
	}})
	router.Get[emptyRequest, hijackResponse]("/hijack", func(context.Context, emptyRequest) (hijackResponse, error) {
		return hijackResponse{err: sentinel}, nil
	}).Name("hijack.takeover")
	router.Get[emptyRequest, readerFromResponse]("/stream", func(context.Context, emptyRequest) (readerFromResponse, error) {
		return readerFromResponse{body: "streamed data"}, nil
	}).Name("stream.fast")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	hijack := newHijackWriter()
	requireResponseAbort(t, func() {
		router.ServeHTTP(hijack, httptest.NewRequest(http.MethodGet, "/hijack", nil))
	})
	if !hijack.hijacked {
		t.Error("custom Response did not receive http.Hijacker")
	}
	if hijack.body.Len() != 0 {
		t.Errorf("hijacked response attempted to write a body: %q", hijack.body.String())
	}
	if hijack.wroteHeader {
		t.Error("hijacked response attempted to write a status")
	}

	stream := newReaderFromWriter()
	router.ServeHTTP(stream, httptest.NewRequest(http.MethodGet, "/stream", nil))
	if stream.readFromCalls != 1 {
		t.Errorf("io.ReaderFrom fast path calls: got %d, want 1", stream.readFromCalls)
	}
	if got := stream.body.String(); got != "streamed data" {
		t.Errorf("streamed body: got %q, want streamed data", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 1 {
		t.Fatalf("OnError calls: got %d, want 1 (%v)", len(reported), reported)
	}
	if !errors.Is(reported[0], ErrResponseInterrupted) {
		t.Errorf("OnError error after hijack: got %v, want ErrResponseInterrupted", reported[0])
	}
	if !errors.Is(reported[0], sentinel) {
		t.Errorf("OnError error: got %v, want the error returned after hijack", reported[0])
	}
}

type flushThenFailResponse struct {
	err error
}

func (r flushThenFailResponse) StatusCode() int { return http.StatusOK }

func (r flushThenFailResponse) Header() http.Header { return http.Header{} }

func (r flushThenFailResponse) WriteTo(_ context.Context, w http.ResponseWriter) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return errors.New("response writer does not support flushing")
	}
	flusher.Flush()
	return r.err
}

type flushWriter struct {
	*countingResponseWriter
	flushed bool
}

func newFlushWriter() *flushWriter {
	return &flushWriter{countingResponseWriter: &countingResponseWriter{}}
}

func (w *flushWriter) Flush() {
	w.flushed = true
	w.wroteHeader = true
}

func TestFlushCountsResponseAsStarted(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("failed after flush")
	var (
		mu       sync.Mutex
		reported []error
	)
	router := NewRouter(Config{OnError: func(_ context.Context, _ RouteInfo, err error) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, err)
	}})
	router.Get[emptyRequest, flushThenFailResponse]("/flush", func(context.Context, emptyRequest) (flushThenFailResponse, error) {
		return flushThenFailResponse{err: sentinel}, nil
	}).Name("flush.fail")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	writer := newFlushWriter()
	requireResponseAbort(t, func() {
		router.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/flush", nil))
	})
	if !writer.flushed {
		t.Fatal("custom Response did not flush")
	}
	if writer.body.Len() != 0 {
		t.Errorf("error after Flush attempted a second response: %q", writer.body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 1 {
		t.Fatalf("OnError calls: got %d, want 1 (%v)", len(reported), reported)
	}
	if !errors.Is(reported[0], ErrResponseInterrupted) {
		t.Errorf("OnError error after Flush: got %v, want ErrResponseInterrupted", reported[0])
	}
	if !errors.Is(reported[0], sentinel) {
		t.Errorf("OnError error: got %v, want the error returned after Flush", reported[0])
	}
}

type failingResponseWriter struct {
	header      http.Header
	writeErr    error
	wroteHeader bool
}

func (w *failingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *failingResponseWriter) WriteHeader(int) {
	w.wroteHeader = true
}

func (w *failingResponseWriter) Write([]byte) (int, error) {
	w.wroteHeader = true
	return 0, w.writeErr
}

func TestOnErrorReceivesOriginalProblemWhenOutputWriteFails(t *testing.T) {
	t.Parallel()

	const marker = "SECRET_CAUSE_MARKER_OUTPUT_PROBLEM"
	cause := errors.New(marker)
	writeErr := errors.New("client disconnected")
	problem := NewProblem(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error").WithCause(cause)
	var (
		mu       sync.Mutex
		reported []error
	)
	router := NewRouter(Config{OnError: func(_ context.Context, _ RouteInfo, err error) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, err)
	}})
	router.Get[emptyRequest, *Problem]("/problem-output", func(context.Context, emptyRequest) (*Problem, error) {
		return problem, nil
	}).Name("problem.output")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	writer := &failingResponseWriter{writeErr: writeErr}
	requireResponseAbort(t, func() {
		router.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/problem-output", nil))
	})
	if !writer.wroteHeader {
		t.Fatal("problem output did not start the response")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 1 {
		t.Fatalf("OnError calls: got %d, want 1 (%v)", len(reported), reported)
	}
	if !errors.Is(reported[0], cause) {
		t.Errorf("OnError lost the original problem cause: got %v", reported[0])
	}
	if got, ok := errors.AsType[*Problem](reported[0]); !ok || got != problem {
		t.Errorf("OnError lost the original problem: got %v", reported[0])
	}
	if !errors.Is(reported[0], writeErr) {
		t.Errorf("OnError lost the write error: got %v", reported[0])
	}
	if !errors.Is(reported[0], ErrResponseInterrupted) {
		t.Errorf("OnError error for interrupted output: got %v, want ErrResponseInterrupted", reported[0])
	}
}

func TestInterruptedWriteFailuresWrapOriginal(t *testing.T) {
	t.Parallel()

	writeErr := errors.New("client gone")
	cause := errors.New("database unavailable")
	var (
		mu       sync.Mutex
		reported []error
	)
	router := NewRouter(Config{OnError: func(_ context.Context, _ RouteInfo, err error) {
		mu.Lock()
		defer mu.Unlock()
		reported = append(reported, err)
	}})
	router.Get[emptyRequest, emptyResponse]("/missing", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, NewProblem(http.StatusNotFound, "MISSING", "Missing")
	}).Name("missing.fail")
	router.Get[emptyRequest, userResponse]("/user", func(context.Context, emptyRequest) (userResponse, error) {
		return userResponse{ID: "1", Name: "Ada"}, nil
	}).Name("user.get")
	router.Get[emptyRequest, emptyResponse]("/broken", func(context.Context, emptyRequest) (emptyResponse, error) {
		return emptyResponse{}, NewProblem(http.StatusInternalServerError, "BROKEN", "Broken").
			WithCause(cause)
	}).Name("broken.fail")
	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	for _, path := range []string{"/missing", "/user", "/broken"} {
		writer := &failingResponseWriter{writeErr: writeErr}
		requireResponseAbort(t, func() {
			router.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, path, nil))
		})
		if !writer.wroteHeader {
			t.Errorf("%s did not start the response", path)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 3 {
		t.Fatalf("OnError calls: got %d, want 3 (%v)", len(reported), reported)
	}
	for i, err := range reported {
		if !errors.Is(err, ErrResponseInterrupted) {
			t.Errorf("call %d: got %v, want ErrResponseInterrupted", i, err)
		}
		if !errors.Is(err, writeErr) {
			t.Errorf("call %d: got %v, want the underlying write error", i, err)
		}
	}
	if !errors.Is(reported[2], cause) {
		t.Errorf("call 2: lost the original cause: %v", reported[2])
	}
	if got, ok := errors.AsType[*Problem](reported[2]); !ok || got.StatusCode() != http.StatusInternalServerError {
		t.Errorf("call 2: lost the original 5xx problem: %v", reported[2])
	}
}

func requireResponseAbort(t *testing.T, serve func()) {
	t.Helper()
	defer func() {
		if got := recover(); got != http.ErrAbortHandler { //nolint:errorlint // net/http recognizes the exact panic value.
			t.Fatalf("response panic = %v, want http.ErrAbortHandler", got)
		}
	}()
	serve()
}

func TestStatusAllowsBody(t *testing.T) {
	t.Parallel()

	for _, status := range []int{100, 101, 199, http.StatusNoContent, http.StatusNotModified} {
		if statusAllowsBody(status) {
			t.Errorf("statusAllowsBody(%d) = true, want false", status)
		}
	}
	for _, status := range []int{200, 201, 205, 301, 404, 500} {
		if !statusAllowsBody(status) {
			t.Errorf("statusAllowsBody(%d) = false, want true", status)
		}
	}
}
