package httpx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
)

// ErrResponseInterrupted is wrapped by every error reported to OnError for a
// write failure after the response had already started. The original error,
// and any 5xx problem the handler meant to report, stay reachable through
// errors.Is and errors.AsType.
var ErrResponseInterrupted = errors.New("httpx: response interrupted")

// Response is an explicit response value that controls status, headers and
// body. A typed handler returns one as its output value.
type Response interface {
	StatusCode() int
	Header() http.Header
	WriteTo(ctx context.Context, w http.ResponseWriter) error
}

// responseError is what OnError receives when a handler returns an explicit
// Response with a 5xx status. If the response is itself an error, such as a
// *Problem, that error is used; otherwise a status error names the status.
func responseError(out any, status int) error {
	if err, ok := out.(error); ok {
		return err
	}
	return fmt.Errorf("httpx: response status %d", status)
}

// interruptedError wraps a write failure that happened after the response
// started, preserving the original error and any 5xx response error.
func interruptedError(original, writeErr error) error {
	if original != nil {
		return fmt.Errorf("%w: %w: %w", ErrResponseInterrupted, original, writeErr)
	}
	return fmt.Errorf("%w: %w", ErrResponseInterrupted, writeErr)
}

// statusAllowsBody reports whether an HTTP status can carry a response body.
// Informational responses, 204 No Content and 304 Not Modified cannot.
func statusAllowsBody(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}

// writeOutput writes a typed handler result: an explicit Response is written
// as-is, any other value is JSON-encoded with the route's success status. A
// value JSON cannot encode is reported to OnError and becomes the normal 500
// before any status is sent; a Response.WriteTo failure is reported too, and
// only becomes a 500 when the Response had not started writing. A failure
// after the response started aborts it with http.ErrAbortHandler.
func (r *Router) writeOutput[Out any](ctx context.Context, w http.ResponseWriter, route *Route, out Out, status int) {
	if response, ok := any(out).(Response); ok {
		if value := reflect.ValueOf(response); value.Kind() == reflect.Pointer && value.IsNil() {
			r.writeError(ctx, route, w, errors.New("httpx: nil response"))
			return
		}
		tracker := &responseTracker{ResponseWriter: w}
		if err := response.WriteTo(ctx, tracker); err != nil {
			if tracker.wroteHeader {
				var original error
				if response.StatusCode() >= 500 {
					original = responseError(any(out), response.StatusCode())
				} else if responseErr, ok := any(out).(error); ok {
					original = responseErr
				}
				r.abortResponse(ctx, route, original, err)
			}
			r.reportError(ctx, route, err)
			r.writeInternalError(ctx, route, w)
			return
		}
		if response.StatusCode() >= 500 {
			r.reportError(ctx, route, responseError(any(out), response.StatusCode()))
		}
		return
	}
	if status == 0 {
		status = http.StatusOK
	}
	var buffer bytes.Buffer
	if err := json.NewEncoder(&buffer).Encode(out); err != nil {
		r.writeError(ctx, route, w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if !statusAllowsBody(status) {
		return
	}
	if _, err := w.Write(buffer.Bytes()); err != nil {
		r.abortResponse(ctx, route, nil, err)
	}
}

// responseTracker records whether a Response wrote its status or body, so a
// later write failure is reported without sending a second response.
type responseTracker struct {
	http.ResponseWriter
	wroteHeader bool
}

func (t *responseTracker) WriteHeader(status int) {
	if status == http.StatusSwitchingProtocols || status >= 200 {
		t.wroteHeader = true
	}
	t.ResponseWriter.WriteHeader(status)
}

func (t *responseTracker) Write(p []byte) (int, error) {
	t.wroteHeader = true
	return t.ResponseWriter.Write(p)
}

// Hijack forwards http.Hijacker so a custom Response can take over the
// connection, counting the hijacked connection as a started response.
func (t *responseTracker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(t.ResponseWriter).Hijack()
	if err == nil {
		t.wroteHeader = true
	}
	return conn, rw, err
}

// ReadFrom forwards io.ReaderFrom so large streams keep the fast path.
func (t *responseTracker) ReadFrom(r io.Reader) (int64, error) {
	t.wroteHeader = true
	if readerFrom, ok := t.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(r)
	}
	return io.Copy(t.ResponseWriter, r)
}

func (t *responseTracker) Flush() {
	_ = t.FlushError()
}

// FlushError follows Unwrap chains and preserves the underlying flush error.
func (t *responseTracker) FlushError() error {
	err := http.NewResponseController(t.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		t.wroteHeader = true
	}
	return err
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (t *responseTracker) Unwrap() http.ResponseWriter {
	return t.ResponseWriter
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
func (r *JSONResponse) WriteTo(_ context.Context, w http.ResponseWriter) error {
	var buffer bytes.Buffer
	if err := json.NewEncoder(&buffer).Encode(r.Body); err != nil {
		return err
	}
	copyHeaders(w.Header(), r.Header())
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(r.StatusCode())
	if !statusAllowsBody(r.StatusCode()) {
		return nil
	}
	_, err := w.Write(buffer.Bytes())
	return err
}

// HTMLResponse writes rendered HTML bytes. Rendering belongs to the caller.
type HTMLResponse struct {
	Headers http.Header
	Body    []byte
	Status  int
}

// HTML builds a response from rendered HTML. Use html/template to escape
// untrusted values when rendering.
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
func (r *HTMLResponse) WriteTo(_ context.Context, w http.ResponseWriter) error {
	copyHeaders(w.Header(), r.Header())
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	w.WriteHeader(r.StatusCode())
	if !statusAllowsBody(r.StatusCode()) {
		return nil
	}
	_, err := w.Write(r.Body) // #nosec G705 -- The caller supplies rendered HTML; escaping here would corrupt it.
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
func (r *RedirectResponse) WriteTo(_ context.Context, w http.ResponseWriter) error {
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

// Stream builds a streaming response. Writing the response takes ownership
// of body if it implements io.Closer and closes it even if no body is sent.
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
func (r *StreamResponse) WriteTo(_ context.Context, w http.ResponseWriter) (err error) {
	if closer, ok := r.Body.(io.Closer); ok {
		defer func() {
			if closeErr := closer.Close(); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}()
	}
	copyHeaders(w.Header(), r.Header())
	if r.ContentType != "" && w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", r.ContentType)
	}
	w.WriteHeader(r.StatusCode())
	if r.Body == nil || !statusAllowsBody(r.StatusCode()) {
		return nil
	}
	_, err = io.Copy(w, r.Body)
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

// WriteTo flushes the headers, then writes and flushes events until the
// request is canceled, the channel closes, or writing fails.
func (r *SSEResponse) WriteTo(ctx context.Context, w http.ResponseWriter) error {
	copyHeaders(w.Header(), r.Header())
	w.WriteHeader(r.StatusCode())
	controller := http.NewResponseController(w)
	if err := controller.Flush(); err != nil {
		return err
	}
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-r.Events:
			if !ok {
				return nil
			}
			if err := writeEvent(w, event); err != nil {
				return err
			}
			if err := controller.Flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeEvent(w io.Writer, event Event) error {
	if strings.ContainsAny(event.ID, "\r\n\x00") || strings.ContainsAny(event.Name, "\r\n") {
		return errors.New("httpx: invalid SSE event ID or name")
	}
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
	data := event.Data
	for {
		i := bytes.IndexAny(data, "\r\n")
		if i < 0 {
			_, err := fmt.Fprintf(w, "data: %s\n\n", data)
			return err
		}
		if _, err := fmt.Fprintf(w, "data: %s\n", data[:i]); err != nil {
			return err
		}
		if data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			i++
		}
		data = data[i+1:]
	}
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
func (r *NoContentResponse) WriteTo(_ context.Context, w http.ResponseWriter) error {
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
		key = http.CanonicalHeaderKey(key)
		switch key {
		case "Set-Cookie":
			dst[key] = slices.Concat(dst[key], values)
		case "Vary":
			var combined []string
			for _, line := range slices.Concat(dst[key], values) {
				for value := range strings.SplitSeq(line, ",") {
					value = strings.TrimSpace(value)
					if value != "" && !containsFold(combined, value) {
						combined = append(combined, value)
					}
				}
			}
			dst[key] = combined
		default:
			dst[key] = slices.Clone(values)
		}
	}
}
