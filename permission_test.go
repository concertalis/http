package httpx

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestInvalidPermissionFailsValidation makes empty permissions and permissions
// with surrounding whitespace a registration error.
func TestInvalidPermissionFailsValidation(t *testing.T) {
	t.Parallel()

	for name, permission := range map[string]string{
		"empty":          "",
		"only spaces":    "   ",
		"leading space":  " users.write",
		"trailing space": "users.write ",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			router := NewRouter(Config{})
			router.Get[emptyRequest, emptyResponse]("/users", func(context.Context, emptyRequest) (emptyResponse, error) {
				return emptyResponse{}, nil
			}).Name("users.list").RequirePermission(permission)

			err := router.Validate()
			if err == nil {
				t.Fatalf("Validate accepted permission %q", permission)
			}
			if !errors.Is(err, ErrInvalidRoute) {
				t.Errorf("Validate error does not wrap ErrInvalidRoute: %v", err)
			}
			if !strings.Contains(err.Error(), "permission") {
				t.Errorf("Validate error %q does not mention permission", err)
			}
		})
	}
}
