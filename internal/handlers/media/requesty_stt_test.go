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

func TestHandleAudioTranscriptions_RequestyForwardMultipart(t *testing.T) {
	var gotPath, gotModel, gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if mr, err := r.MultipartReader(); err == nil {
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				if p.FormName() == "model" {
					b, _ := io.ReadAll(p)
					gotModel = strings.TrimSpace(string(b))
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"halo dunia","language":"indonesian","duration":1.5,"segments":[{"id":0,"start":0,"end":1.5,"text":"halo dunia"}]}`))
	}))
	defer upstream.Close()
	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()
	connData, _ := json.Marshal(map[string]any{"apiKey": "rq-test", "baseUrl": upstream.URL})
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-rq', 'requesty', 'apikey', 'Requesty Test', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(connData)); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	handler := newTestMediaHandler(db.NewRepo(database))
	body, contentType := buildTranslationMultipart(t, "speech.mp3", []byte("dummy mp3 audio"), "requesty/deepinfra/openai/whisper-large-v3")
	req := httptest.NewRequest("POST", "/v1/audio/transcriptions", body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	handler.HandleAudioTranscriptions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/v1/audio/transcriptions" {
		t.Errorf("upstream path = %q, want /v1/audio/transcriptions", gotPath)
	}
	if gotAuth != "Bearer rq-test" {
		t.Errorf("upstream auth = %q, want Bearer rq-test", gotAuth)
	}
	if gotModel != "deepinfra/openai/whisper-large-v3" {
		t.Errorf("upstream model = %q, want deepinfra/openai/whisper-large-v3", gotModel)
	}
	if !strings.Contains(rec.Body.String(), `"segments"`) {
		t.Errorf("expected segments in response, got %s", rec.Body.String())
	}
}

func TestHandleAudioTranscriptions_RequestyComboRewritesMultipartModel(t *testing.T) {
	var gotModels []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mr, err := r.MultipartReader(); err == nil {
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				if p.FormName() == "model" {
					b, _ := io.ReadAll(p)
					gotModels = append(gotModels, strings.TrimSpace(string(b)))
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"halo","segments":[{"start":0,"end":1,"text":"halo"}]}`))
	}))
	defer upstream.Close()
	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()
	connData, _ := json.Marshal(map[string]any{"apiKey": "rq-test", "baseUrl": upstream.URL})
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-rq', 'requesty', 'apikey', 'Requesty Test', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(connData)); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	if _, err := database.Exec(`CREATE TABLE IF NOT EXISTS combos (
		id TEXT PRIMARY KEY,
		name TEXT UNIQUE NOT NULL,
		kind TEXT,
		models TEXT NOT NULL,
		strategy TEXT DEFAULT 'fallback',
		createdAt TEXT NOT NULL,
		updatedAt TEXT NOT NULL,
		matchRules TEXT DEFAULT '',
		customPrompt TEXT DEFAULT ''
	)`); err != nil {
		t.Fatalf("create combos table: %v", err)
	}
	repo := db.NewRepo(database)
	modelsJSON := `["requesty/deepinfra/openai/whisper-large-v3-turbo","requesty/deepinfra/openai/whisper-large-v3"]`
	if err := repo.CreateCombo("combo-stt", "shrn-whisper", "stt", modelsJSON, "fallback", ""); err != nil {
		t.Fatalf("seed combo: %v", err)
	}
	handler := newTestMediaHandler(repo)
	body, contentType := buildTranslationMultipart(t, "speech.mp3", []byte("dummy mp3 audio"), "shrn-whisper")
	req := httptest.NewRequest("POST", "/v1/audio/transcriptions", body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	handler.HandleAudioTranscriptions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(gotModels) != 1 || gotModels[0] != "deepinfra/openai/whisper-large-v3-turbo" {
		t.Errorf("upstream model parts = %v, want deepinfra/openai/whisper-large-v3-turbo", gotModels)
	}
}
