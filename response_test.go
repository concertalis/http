package httpx

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
	if err := response.WriteTo(rec); err != nil {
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
	if err := response.WriteTo(rec); err != nil {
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
	if err := response.WriteTo(rec); err != nil {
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
	if err := response.WriteTo(rec); err != nil {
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
	if err := response.WriteTo(rec); err != nil {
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
	if err := response.WriteTo(rec); err != nil {
		t.Fatalf("NoContent WriteTo: %v", err)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("NoContent body: got %q", rec.Body.String())
	}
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
