package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Kenari had no live-catalogue entry, so "Import from /models" answered 400
// "does not support models listing" for every connection.
func TestHandleGetConnectionModels_Kenari(t *testing.T) {
	repo, cleanup := setupNodeTestDB(t)
	defer cleanup()
	router := setupTestRouter(repo)
	if _, err := repo.RawDB().Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-ki', 'kenari', 'apikey', 'K', 1, 1, '{"apiKey":"ki-x"}', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	withProbeStub(t, func(_ int, p capturedProbe) (int, []byte, error) {
		if p.url != "https://kenari.id/v1/models" || p.headers.Get("Authorization") != "Bearer ki-x" {
			t.Errorf("probe = %s auth %q", p.url, p.headers.Get("Authorization"))
		}
		return http.StatusOK, []byte(`{"object":"list","data":[
			{"id":"glm-5-3","endpoints":["chat"],"context_length":1000000,"max_output_tokens":131072},
			{"id":"veo-3.1-lite","endpoints":["videos"]}]}`), nil
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers/conn-ki/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var out struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Models) != 1 || out.Models[0]["id"] != "glm-5-3" || out.Models[0]["maxOutputTokens"] != float64(131072) {
		t.Fatalf("models = %v, want only glm-5-3 with its output limit", out.Models)
	}
}
