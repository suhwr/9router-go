package chat

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A combo names no provider, so only the dispatch step can apply a policy of
// the provider it picked. The upstream must not receive what the policy guards.
func TestProviderPolicyActsOnAComboMember(t *testing.T) {
	for _, tt := range []struct {
		action  string
		scopeID string
		want    int
		reaches bool
	}{
		{"mask", "openai", http.StatusOK, false},
		{"block", "openai", http.StatusUnavailableForLegalReasons, false},
		{"block", "groq", http.StatusOK, true},
	} {
		t.Run(tt.action+" "+tt.scopeID, func(t *testing.T) {
			var received []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				received = append(received, string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(schemaCompletion("ok")))
			}))
			t.Cleanup(upstream.Close)
			repo, database := seedSchemaTarget(t, upstream.URL, `{"detectors":["pii"],"action":"`+tt.action+`"}`)
			if _, err := database.Exec(`UPDATE guardrail_policies SET scope = 'provider', scope_id = ?`, tt.scopeID); err != nil {
				t.Fatal(err)
			}

			rec := httptest.NewRecorder()
			NewChatHandler(repo).HandleChatCompletions(rec, httptest.NewRequest(http.MethodPost, "/chat/completions",
				strings.NewReader(`{"model":"schema-combo","messages":[{"role":"user","content":"mail jane.doe@example.com"}]}`)))

			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.want, rec.Body)
			}
			if got := strings.Contains(strings.Join(received, ""), "jane.doe@example.com"); got != tt.reaches {
				t.Errorf("address reached the provider = %v, want %v", got, tt.reaches)
			}
		})
	}
}
