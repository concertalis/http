package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
)

// FieldProblem is one field-level entry in a problem response. Code is a stable
// machine-readable value; Message is a translation key; Detail is text for
// developers and logs.
type FieldProblem struct {
	Field   string `json:"field"`
	Message string `json:"message,omitempty"`
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
}

// Problem is an RFC 9457 problem detail and a Go error. It never carries a
// stack trace or an internal error string.
type Problem struct {
	cause    error
	Type     string         `json:"type,omitempty"`
	Title    string         `json:"title"`
	Detail   string         `json:"detail,omitempty"`
	Instance string         `json:"instance,omitempty"`
	Code     string         `json:"code"`
	Errors   []FieldProblem `json:"errors,omitempty"`
	Status   int            `json:"status"`
}

// NewProblem builds a problem whose type is about:blank, the RFC 9457 default
// for a problem that has no dedicated type URI.
func NewProblem(status int, code, title string) *Problem {
	return &Problem{Type: "about:blank", Title: title, Status: status, Code: code}
}

// Error renders only the code and title, so logging a problem never logs a
// payload or a field value.
func (p *Problem) Error() string {
	return fmt.Sprintf("%s: %s", p.Code, p.Title)
}

// WithCause returns a copy with the error attached for logging through OnError.
// The cause is never written into the JSON, Error() or a header; it is reachable
// only through Unwrap, and formatting a Problem omits it.
func (p *Problem) WithCause(err error) *Problem {
	out := *p
	out.Errors = slices.Clone(p.Errors)
	out.cause = err
	return &out
}

// Unwrap returns the cause attached with WithCause, so errors.Is and
// errors.AsType see it.
func (p *Problem) Unwrap() error {
	return p.cause
}

// problemFormat is Problem without its methods, used to format a copy whose
// cause is cleared so fmt never renders the cause.
type problemFormat Problem

// Format renders a Problem without leaking its cause or private detail through
// logging. As an error, %v, %s, %q and %+v render only the code and title, as
// Problem.Error does; %#v and other verbs use a copy without the cause, so fmt
// never exposes the unexported cause field. A Problem value follows the same
// rules.
func (p Problem) Format(s fmt.State, verb rune) {
	if verb == 's' || verb == 'q' || (verb == 'v' && !s.Flag('#')) {
		_, _ = fmt.Fprintf(s, fmt.FormatString(s, verb), p.Error())
		return
	}
	safe := problemFormat(p)
	safe.cause = nil
	_, _ = fmt.Fprintf(s, fmt.FormatString(s, verb), safe)
}

// WithDetail returns a copy with developer-authored detail.
func (p *Problem) WithDetail(detail string) *Problem {
	out := *p
	out.Errors = slices.Clone(p.Errors)
	out.Detail = detail
	return &out
}

// WithFieldProblems returns a copy with additional field-level entries.
func (p *Problem) WithFieldProblems(problems ...FieldProblem) *Problem {
	out := *p
	out.Errors = slices.Concat(p.Errors, problems)
	return &out
}

// StatusCode reports the problem status, which is authoritative for the
// response. A zero status is an internal error.
func (p *Problem) StatusCode() int {
	if p.Status == 0 {
		return http.StatusInternalServerError
	}
	return p.Status
}

// Header returns the problem content type.
func (p *Problem) Header() http.Header {
	return http.Header{"Content-Type": []string{"application/problem+json"}}
}

// WriteTo writes application/problem+json.
func (p *Problem) WriteTo(_ context.Context, w http.ResponseWriter) error {
	var buffer bytes.Buffer
	if err := json.NewEncoder(&buffer).Encode(p); err != nil {
		return err
	}
	copyHeaders(w.Header(), p.Header())
	w.WriteHeader(p.StatusCode())
	if !statusAllowsBody(p.StatusCode()) {
		return nil
	}
	_, err := w.Write(buffer.Bytes())
	return err
}

func (r *Router) writeInternalError(ctx context.Context, route *Route, w http.ResponseWriter) {
	problem := NewProblem(http.StatusInternalServerError, "INTERNAL_ERROR", "Internal Server Error").
		WithDetail("The server could not complete the request.")
	if err := problem.WriteTo(ctx, w); err != nil {
		r.abortResponse(ctx, route, problem, err)
	}
}
