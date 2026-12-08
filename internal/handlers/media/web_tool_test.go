package media

import (
	"strings"
	"testing"
)

func TestRunWebFetchUsesPublicHandlerValidation(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKING", "false")
	repo, cleanup := setupMediaTestDB(t)
	defer cleanup()
	h := newTestMediaHandler(repo)

	tests := []struct {
		name   string
		target string
		want   string
	}{
		{"invalid scheme", "ftp://example.test/", "invalid url format"},
		{"private destination", "http://127.0.0.1/", "address_forbidden"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := h.RunWebFetch(t.Context(), tt.target)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("RunWebFetch error = %v, want %q", err, tt.want)
			}
		})
	}
}
