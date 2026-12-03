package conformance_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	httpx "github.com/concertalis/http"
	"github.com/concertalis/http/conformance"
)

type widget struct {
	Name string `json:"name"`
}

// TestRunChecksThePublicContract proves the helpers run against a real router:
// a typed GET, a typed POST with a success status, an RFC 9457 problem and an
// unmatched route.
func TestRunChecksThePublicContract(t *testing.T) {
	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, widget]("/widgets/{id}", func(_ context.Context, _ struct{}) (widget, error) {
		return widget{Name: "gear"}, nil
	}).Name("widgets.get")
	router.Post[widget, widget]("/widgets", func(_ context.Context, in widget) (widget, error) {
		return in, nil
	}).Name("widgets.create").Status(http.StatusCreated)
	router.Get[struct{}, struct{}]("/failed", func(_ context.Context, _ struct{}) (struct{}, error) {
		return struct{}{}, httpx.NewProblem(http.StatusConflict, "WIDGET_CONFLICT", "Widget conflict")
	}).Name("widgets.failed")

	if err := router.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	conformance.Run(t, router, []conformance.Case{
		{
			Name:            "typed GET",
			Method:          http.MethodGet,
			Target:          "/widgets/1",
			WantStatus:      http.StatusOK,
			WantContentType: "application/json",
			WantBody:        `{"name":"gear"}`,
		},
		{
			Name:       "typed POST",
			Method:     http.MethodPost,
			Target:     "/widgets",
			Body:       `{"name":"cog"}`,
			WantStatus: http.StatusCreated,
			WantBody:   `{"name":"cog"}`,
		},
		{
			Name:            "problem",
			Method:          http.MethodGet,
			Target:          "/failed",
			WantStatus:      http.StatusConflict,
			WantContentType: "application/problem+json",
			WantProblemCode: "WIDGET_CONFLICT",
		},
		{
			Name:       "unmatched",
			Method:     http.MethodGet,
			Target:     "/absent",
			WantStatus: http.StatusNotFound,
		},
	})

	conformance.CheckDescriptors(t, router.Descriptors())
}

// TestInternalErrorDoesNotLeak checks the fixed 500 problem the helper asserts:
// the code is stable and the original error text never reaches the body.
func TestInternalErrorDoesNotLeak(t *testing.T) {
	router := httpx.NewRouter(httpx.Config{})
	router.Get[struct{}, struct{}]("/failed", func(_ context.Context, _ struct{}) (struct{}, error) {
		return struct{}{}, errors.New("secret database detail")
	}).Name("widgets.failed")

	recorder := conformance.Do(router, http.MethodGet, "/failed", "")
	conformance.CheckProblem(t, recorder, http.StatusInternalServerError, "INTERNAL_ERROR")
	if strings.Contains(recorder.Body.String(), "secret") {
		t.Errorf("internal error body leaks the original error: %s", recorder.Body.String())
	}
}
