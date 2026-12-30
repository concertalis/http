package httpx

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

type orderedJSON struct{}

func (orderedJSON) MarshalJSONTo(enc *jsontext.Encoder) error {
	return enc.WriteValue(jsontext.Value(`{"z":1,"a":2}`))
}

func TestResponseKeepsCustomJSONOrder(t *testing.T) {
	t.Parallel()

	router := NewRouter(Config{})
	router.Get("/", func(context.Context, emptyRequest) (orderedJSON, error) { return orderedJSON{}, nil })
	rec := serve(t, router, http.MethodGet, "/", "")
	if got, want := rec.Body.String(), "{\"z\":1,\"a\":2}\n"; rec.Code != http.StatusOK || got != want {
		t.Fatalf("got %d %q, want 200 %q", rec.Code, got, want)
	}
}

type closableStream struct {
	io.Reader
	closes int
}

func (s *closableStream) Close() error {
	s.closes++
	return nil
}

func TestStreamClosesBody(t *testing.T) {
	t.Parallel()

	broken := errors.New("read failed")
	for _, tc := range []struct {
		reader io.Reader
		err    error
		name   string
		status int
	}{
		{strings.NewReader("body"), nil, "success", http.StatusOK},
		{strings.NewReader("body"), nil, "no content", http.StatusNoContent},
		{strings.NewReader("body"), nil, "not modified", http.StatusNotModified},
		{&failingReader{err: broken}, broken, "read error", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &closableStream{Reader: tc.reader}
			err := Stream(tc.status, "text/plain", body).WriteTo(t.Context(), httptest.NewRecorder())
			if body.closes != 1 || !errors.Is(err, tc.err) {
				t.Fatalf("closed %d times, error %v; want one close and %v", body.closes, err, tc.err)
			}
		})
	}
}

func TestSSEFramesMultilineEvents(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, want string
		event      Event
		valid      bool
	}{
		{
			"data", "event: note\ndata: one\ndata: two\ndata: \ndata: three\ndata: \n\n",
			Event{Name: "note", Data: []byte("one\r\ntwo\n\rthree\r")},
			true,
		},
		{"line break in name", "", Event{ID: "17", Name: "two\nwords"}, false},
		{"line break in ID", "", Event{ID: "1\r2"}, false},
		{"NUL in ID", "", Event{ID: "1\x002"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan Event, 1)
			events <- tc.event
			close(events)
			rec := httptest.NewRecorder()
			err := SSE(events).WriteTo(t.Context(), rec)
			if (err == nil) != tc.valid || rec.Body.String() != tc.want {
				t.Fatalf("got %q, %v; want %q (valid: %t)", rec.Body, err, tc.want, tc.valid)
			}
		})
	}
}

func TestResponseMergesCookiesAndVary(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	rec.Header().Set("Set-Cookie", "session=kept")
	rec.Header().Set("Vary", "Origin, Accept-Encoding")
	rec.Header().Set("X-Example", "old")
	out := JSON(http.StatusOK, "ok")
	out.Header().Set("Set-Cookie", "theme=dark")
	out.Header().Set("Vary", "origin, Accept-Language, ORIGIN")
	out.Header().Set("X-Example", "new")
	if err := out.WriteTo(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	h := rec.Header()
	if !slices.Equal(h.Values("Set-Cookie"), []string{"session=kept", "theme=dark"}) ||
		strings.Join(h.Values("Vary"), ", ") != "Origin, Accept-Encoding, Accept-Language" ||
		!slices.Equal(h.Values("X-Example"), []string{"new"}) {
		t.Fatalf("wrong merged headers: %v", h)
	}
}

func TestResponseTypesImplementResponse(t *testing.T) {
	t.Parallel()

	var (
		_ Response = JSON(0, nil)
		_ Response = HTML(0, nil)
		_ Response = Redirect(0, "")
		_ Response = Stream(0, "", nil)
		_ Response = SSE(nil)
		_ Response = NoContent()
		_ Response = NewProblem(0, "", "")
	)
}

func TestJSONResponse(t *testing.T) {
	t.Parallel()

	response := JSON(0, map[string]string{"ok": "yes"})
	response.Header().Set("X-Test", "json")
	if got := response.StatusCode(); got != http.StatusOK {
		t.Errorf("JSON default status: got %d, want 200", got)
	}

	rec := httptest.NewRecorder()
	if err := response.WriteTo(t.Context(), rec); err != nil {
		t.Fatalf("JSON WriteTo: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("JSON status: got %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("JSON content type: got %q", got)
	}
	if got := rec.Header().Get("X-Test"); got != "json" {
		t.Errorf("JSON header: got %q", got)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode JSON body: %v", err)
	}
	if body["ok"] != "yes" {
		t.Errorf("JSON body: got %v", body)
	}
}

func TestHTMLResponse(t *testing.T) {
	t.Parallel()

	response := HTML(http.StatusCreated, []byte("<p>ok</p>"))
	if got := response.StatusCode(); got != http.StatusCreated {
		t.Errorf("HTML status: got %d, want 201", got)
	}
	rec := httptest.NewRecorder()
	if err := response.WriteTo(t.Context(), rec); err != nil {
		t.Fatalf("HTML WriteTo: %v", err)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("HTML content type: got %q", got)
	}
	if got := rec.Body.String(); got != "<p>ok</p>" {
		t.Errorf("HTML body: got %q", got)
	}
}

func TestRedirectResponse(t *testing.T) {
	t.Parallel()

	response := Redirect(http.StatusTemporaryRedirect, "/elsewhere")
	if got := response.StatusCode(); got != http.StatusTemporaryRedirect {
		t.Errorf("Redirect status: got %d, want 307", got)
	}
	if got := response.Header().Get("Location"); got != "/elsewhere" {
		t.Errorf("Redirect location: got %q", got)
	}
	rec := httptest.NewRecorder()
	if err := response.WriteTo(t.Context(), rec); err != nil {
		t.Fatalf("Redirect WriteTo: %v", err)
	}
	if rec.Code != http.StatusTemporaryRedirect {
		t.Errorf("Redirect written status: got %d, want 307", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/elsewhere" {
		t.Errorf("Redirect written location: got %q", got)
	}
}

func TestStreamResponse(t *testing.T) {
	t.Parallel()

	response := Stream(http.StatusOK, "text/plain", strings.NewReader("streamed"))
	rec := httptest.NewRecorder()
	if err := response.WriteTo(t.Context(), rec); err != nil {
		t.Fatalf("Stream WriteTo: %v", err)
	}
	if got := rec.Body.String(); got != "streamed" {
		t.Errorf("Stream body: got %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain" {
		t.Errorf("Stream content type: got %q", got)
	}
}

func TestSSEResponse(t *testing.T) {
	t.Parallel()

	events := make(chan Event, 1)
	events <- Event{ID: "1", Name: "tick", Data: []byte("hello")}
	close(events)

	response := SSE(events)
	if got := response.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("SSE content type: got %q", got)
	}
	rec := httptest.NewRecorder()
	if err := response.WriteTo(t.Context(), rec); err != nil {
		t.Fatalf("SSE WriteTo: %v", err)
	}
	body := rec.Body.String()
	for _, want := range []string{"id: 1", "event: tick", "data: hello"} {
		if !strings.Contains(body, want) {
			t.Errorf("SSE body missing %q: %s", want, body)
		}
	}
}

func TestNoContentResponse(t *testing.T) {
	t.Parallel()

	response := NoContent()
	if got := response.StatusCode(); got != http.StatusNoContent {
		t.Errorf("NoContent status: got %d, want 204", got)
	}
	rec := httptest.NewRecorder()
	if err := response.WriteTo(t.Context(), rec); err != nil {
		t.Fatalf("NoContent WriteTo: %v", err)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("NoContent body: got %q", rec.Body.String())
	}
}

type unwrapOnlyWriter struct{ http.ResponseWriter }

func (w unwrapOnlyWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type eventWriter struct {
	*httptest.ResponseRecorder
	flushed []string
}

func (w *eventWriter) Flush() {
	w.ResponseRecorder.Flush()
	w.flushed = append(w.flushed, w.Body.String())
}

func TestSSEFlushesAndEndsOnCancellation(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		events := make(chan Event, 2)
		defer close(events)
		router := NewRouter(Config{})
		router.Get("/", func(context.Context, emptyRequest) (*SSEResponse, error) { return SSE(events), nil })
		router.Use(MiddlewareSpec{Name: "wrapper", Middleware: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				next.ServeHTTP(unwrapOnlyWriter{w}, req)
			})
		}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		writer := &eventWriter{ResponseRecorder: httptest.NewRecorder()}
		done := make(chan struct{})
		go func() {
			defer close(done)
			router.ServeHTTP(writer, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
		}()
		synctest.Wait()
		if !slices.Equal(writer.flushed, []string{""}) {
			t.Fatalf("initial flushes: got %q, want just headers", writer.flushed)
		}
		events <- Event{Data: []byte("first")}
		events <- Event{Data: []byte("second")}
		synctest.Wait()
		if want := []string{"", "data: first\n\n", "data: first\n\ndata: second\n\n"}; !slices.Equal(writer.flushed, want) {
			t.Fatalf("flushes: got %q, want %q", writer.flushed, want)
		}
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("canceled SSE did not return with its event channel still open")
		}
	})
}

func TestUpload(t *testing.T) {
	t.Parallel()

	upload := Upload{
		Field:       "file",
		FileName:    "avatar.png",
		ContentType: "image/png",
		Size:        3,
		Open: func() (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("png")), nil
		},
	}
	reader, err := upload.Open()
	if err != nil {
		t.Fatalf("Upload.Open: %v", err)
	}
	defer func() { _ = reader.Close() }()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read upload: %v", err)
	}
	if got := string(data); got != "png" {
		t.Errorf("upload data: got %q", got)
	}
}
