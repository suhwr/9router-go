package media

import (
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/db"
)

func TestHandleModerations_ForwardsOpenAICompatibleRequest(t *testing.T) {
	var gotPath, gotModel, gotAuth string
	var gotInput string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
			Input string `json:"input"`
		}
		_ = json.Unmarshal(b, &req)
		gotModel, gotInput = req.Model, req.Input
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"modr-1","model":"omni-moderation-latest","results":[{"flagged":true,"categories":{"sexual":true},"category_scores":{"sexual":0.99}}]}`))
	}))
	defer upstream.Close()
	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()
	connData, _ := json.Marshal(map[string]any{"apiKey": "sk-mod", "baseUrl": upstream.URL})
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-mod', 'openai', 'apikey', 'OpenAI Moderation Test', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(connData)); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	handler := newTestMediaHandler(db.NewRepo(database))
	req := httptest.NewRequest("POST", "/v1/moderations", strings.NewReader(`{"model":"openai/omni-moderation-latest","input":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.HandleModerations(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/v1/moderations" {
		t.Errorf("upstream path = %q, want /v1/moderations", gotPath)
	}
	if gotAuth != "Bearer sk-mod" {
		t.Errorf("upstream auth = %q, want Bearer sk-mod", gotAuth)
	}
	if gotModel != "omni-moderation-latest" {
		t.Errorf("upstream model = %q, want omni-moderation-latest", gotModel)
	}
	if gotInput != "x" {
		t.Errorf("upstream input = %q, want x", gotInput)
	}
	if !strings.Contains(rec.Body.String(), `"flagged":true`) {
		t.Errorf("response body not passed through: %s", rec.Body.String())
	}
}

func TestHandleModerations_RejectsInvalidRequests(t *testing.T) {
	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()
	handler := newTestMediaHandler(db.NewRepo(database))
	for name, body := range map[string]string{
		"invalid json":  "{",
		"missing model": `{"input":"x"}`,
		"blank model":   `{"model":"  ","input":"x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/v1/moderations", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.HandleModerations(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
