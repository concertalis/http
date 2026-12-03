package httpx

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
)

// Response is an explicit response value that controls status, headers and
// body. A typed handler returns one as its output value.
type Response interface {
	StatusCode() int
	Header() http.Header
	WriteTo(w http.ResponseWriter) error
}

// writeOutput writes a typed handler result: an explicit Response is written
// as-is, any other value is JSON-encoded with the route's success status.
func writeOutput[Out any](w http.ResponseWriter, out Out, status int) {
	if response, ok := any(out).(Response); ok {
		_ = response.WriteTo(w)
		return
	}
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

// JSONResponse writes an arbitrary value as application/json.
type JSONResponse struct {
	Body    any
	Headers http.Header
	Status  int
}

// JSON builds a JSON response.
func JSON(status int, body any) *JSONResponse {
	return &JSONResponse{Status: status, Body: body, Headers: http.Header{}}
}

// StatusCode reports the response status.
func (r *JSONResponse) StatusCode() int {
	if r.Status == 0 {
		return http.StatusOK
	}
	return r.Status
}

// Header returns the mutable response headers.
func (r *JSONResponse) Header() http.Header {
	if r.Headers == nil {
		r.Headers = http.Header{}
	}
	return r.Headers
}

// WriteTo writes the response.
func (r *JSONResponse) WriteTo(w http.ResponseWriter) error {
	copyHeaders(w.Header(), r.Header())
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(r.StatusCode())
	return json.NewEncoder(w).Encode(r.Body)
}

// HTMLResponse writes rendered HTML bytes. Rendering belongs to the caller.
type HTMLResponse struct {
	Headers http.Header
	Body    []byte
	Status  int
}

// HTML builds an HTML response.
func HTML(status int, body []byte) *HTMLResponse {
	return &HTMLResponse{Status: status, Body: body, Headers: http.Header{}}
}

// StatusCode reports the response status.
func (r *HTMLResponse) StatusCode() int {
	if r.Status == 0 {
		return http.StatusOK
	}
	return r.Status
}

// Header returns the mutable response headers.
func (r *HTMLResponse) Header() http.Header {
	if r.Headers == nil {
		r.Headers = http.Header{}
	}
	return r.Headers
}

// WriteTo writes the response.
func (r *HTMLResponse) WriteTo(w http.ResponseWriter) error {
	copyHeaders(w.Header(), r.Header())
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	w.WriteHeader(r.StatusCode())
	_, err := w.Write(r.Body)
	return err
}

// RedirectResponse writes a 3xx redirect.
type RedirectResponse struct {
	Location string
	Status   int
}

// Redirect builds a redirect response. A zero status is 302 Found.
func Redirect(status int, location string) *RedirectResponse {
	return &RedirectResponse{Status: status, Location: location}
}

// StatusCode reports the redirect status.
func (r *RedirectResponse) StatusCode() int {
	if r.Status == 0 {
		return http.StatusFound
	}
	return r.Status
}

// Header returns the Location header.
func (r *RedirectResponse) Header() http.Header {
	return http.Header{"Location": []string{r.Location}}
}

// WriteTo writes the redirect.
func (r *RedirectResponse) WriteTo(w http.ResponseWriter) error {
	copyHeaders(w.Header(), r.Header())
	w.WriteHeader(r.StatusCode())
	return nil
}

// StreamResponse writes an unbounded or file reader. A stream is never
// pretended to be an ordinary JSON DTO.
type StreamResponse struct {
	Body        io.Reader
	Headers     http.Header
	ContentType string
	Status      int
}

// Stream builds a streaming response.
func Stream(status int, contentType string, body io.Reader) *StreamResponse {
	return &StreamResponse{Status: status, ContentType: contentType, Body: body, Headers: http.Header{}}
}

// StatusCode reports the response status.
func (r *StreamResponse) StatusCode() int {
	if r.Status == 0 {
		return http.StatusOK
	}
	return r.Status
}

// Header returns the mutable response headers.
func (r *StreamResponse) Header() http.Header {
	if r.Headers == nil {
		r.Headers = http.Header{}
	}
	return r.Headers
}

// WriteTo copies the stream to the response.
func (r *StreamResponse) WriteTo(w http.ResponseWriter) error {
	copyHeaders(w.Header(), r.Header())
	if r.ContentType != "" && w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", r.ContentType)
	}
	w.WriteHeader(r.StatusCode())
	if r.Body == nil {
		return nil
	}
	_, err := io.Copy(w, r.Body)
	return err
}

// Event is one server-sent event.
type Event struct {
	ID   string
	Name string
	Data []byte
}

// SSEResponse writes a text/event-stream from a channel.
type SSEResponse struct {
	Events <-chan Event
}

// SSE builds a server-sent-events response.
func SSE(events <-chan Event) *SSEResponse {
	return &SSEResponse{Events: events}
}

// StatusCode reports the response status.
func (r *SSEResponse) StatusCode() int {
	return http.StatusOK
}

// Header returns the stream headers.
func (r *SSEResponse) Header() http.Header {
	return http.Header{
		"Content-Type":  []string{"text/event-stream"},
		"Cache-Control": []string{"no-cache"},
	}
}

// WriteTo writes every event until the channel closes or the writer fails.
func (r *SSEResponse) WriteTo(w http.ResponseWriter) error {
	copyHeaders(w.Header(), r.Header())
	w.WriteHeader(r.StatusCode())
	flusher, _ := w.(http.Flusher)
	for event := range r.Events {
		if event.ID != "" {
			if _, err := fmt.Fprintf(w, "id: %s\n", event.ID); err != nil {
				return err
			}
		}
		if event.Name != "" {
			if _, err := fmt.Fprintf(w, "event: %s\n", event.Name); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", event.Data); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	return nil
}

// NoContentResponse writes a 204 with no body.
type NoContentResponse struct{}

// NoContent builds a 204 response.
func NoContent() *NoContentResponse {
	return &NoContentResponse{}
}

// StatusCode reports 204.
func (r *NoContentResponse) StatusCode() int {
	return http.StatusNoContent
}

// Header returns an empty header set.
func (r *NoContentResponse) Header() http.Header {
	return http.Header{}
}

// WriteTo writes the status line only.
func (r *NoContentResponse) WriteTo(w http.ResponseWriter) error {
	w.WriteHeader(r.StatusCode())
	return nil
}

// Upload is one multipart file exposed to a handler. Open is called exactly
// once by the handler.
type Upload struct {
	Open        func() (io.ReadCloser, error)
	Field       string
	FileName    string
	ContentType string
	Size        int64
}

func copyHeaders(dst, src http.Header) {
	for key, values := range src {
		dst[key] = slices.Clone(values)
	}
}
