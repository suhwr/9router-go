package media

import (
	"bytes"
	json "encoding/json/v2"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/chat"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/translator"
)

func setupMediaUsageTrackingDB(t *testing.T) (*MediaHandler, *db.Repo, func()) {
	t.Helper()
	database, cleanup := setupMultimodalTestDB(t)
	if _, err := database.Exec(codexUsageHistorySchema); err != nil {
		cleanup()
		t.Fatalf("create usageHistory: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS agent_sessions (
			id TEXT PRIMARY KEY,
			client_key TEXT NOT NULL DEFAULT '',
			client_session_id TEXT,
			first_seen_at TEXT NOT NULL,
			last_seen_at TEXT NOT NULL,
			request_count INTEGER NOT NULL DEFAULT 0,
			error_count INTEGER NOT NULL DEFAULT 0,
			tokens_input INTEGER NOT NULL DEFAULT 0,
			tokens_output INTEGER NOT NULL DEFAULT 0,
			tokens_cache_read INTEGER NOT NULL DEFAULT 0,
			tokens_cache_creation INTEGER NOT NULL DEFAULT 0,
			tokens_reasoning INTEGER NOT NULL DEFAULT 0,
			cost REAL NOT NULL DEFAULT 0,
			last_provider TEXT,
			last_model TEXT,
			last_connection_id TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS requestDetails (
			id TEXT PRIMARY KEY, timestamp TEXT, provider TEXT, model TEXT,
			connectionId TEXT, status TEXT, data TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS usageDaily (dateKey TEXT PRIMARY KEY, data TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS usageErrors (
			id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp TEXT, provider TEXT, model TEXT,
			connectionId TEXT, apiKey TEXT, clientKey TEXT, endpoint TEXT, errors INTEGER DEFAULT 0, lastUsed TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS combos (
			id TEXT PRIMARY KEY, name TEXT UNIQUE NOT NULL, kind TEXT, models TEXT NOT NULL,
			strategy TEXT DEFAULT 'fallback', createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL,
			matchRules TEXT DEFAULT '', customPrompt TEXT DEFAULT ''
		)`,
	} {
		if _, err := database.Exec(stmt); err != nil {
			cleanup()
			t.Fatalf("create usage table: %v", err)
		}
	}
	if err := db.EnsureAdditiveColumns(database); err != nil {
		cleanup()
		t.Fatalf("additive columns: %v", err)
	}
	repo := db.NewRepo(database)
	return newTestMediaHandler(repo), repo, cleanup
}

func TestHandleModerations_LogsEstimatedInputTokensAndZeroCache(t *testing.T) {
	chat.SetUsageWritesSynchronousForTest(true)
	defer chat.SetUsageWritesSynchronousForTest(false)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"modr-1","model":"omni-moderation-latest","results":[{"flagged":false,"categories":{},"category_scores":{}}]}`))
	}))
	defer upstream.Close()
	handler, repo, cleanup := setupMediaUsageTrackingDB(t)
	defer cleanup()
	connData, _ := json.Marshal(map[string]any{"apiKey": "sk-mod", "baseUrl": upstream.URL})
	if _, err := repo.RawDB().Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-mod', 'openai', 'apikey', 'OpenAI Moderation Test', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(connData)); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	body := `{"model":"openai/omni-moderation-latest","input":"a long moderation payload that used to be estimated as prompt tokens"}`
	req := httptest.NewRequest("POST", "/v1/moderations", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := handlerutil.WithServiceKind(req.Context(), "moderation")
	ctx = translator.WithRequestedModel(ctx, "shrn-moderation")
	ctx = handlerutil.WithComboName(ctx, "shrn-moderation")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	handler.HandleModerations(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	rows, err := repo.GetRecentUsageHistory(10)
	if err != nil {
		t.Fatalf("recent usage: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("usageHistory rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Endpoint != "/v1/moderations" || row.PromptTokens <= 0 || row.CompletionTokens != 0 {
		t.Fatalf("usage row = %+v, want moderation endpoint with estimated promptTokens>0 and completionTokens=0", row)
	}
	if !strings.Contains(row.Tokens, `"cached_tokens":0`) {
		t.Errorf("moderation cached_tokens must stay 0, got %s", row.Tokens)
	}
	if !strings.Contains(row.Tokens, `"input":{"source":"estimated","method":"media_estimate"}`) {
		t.Errorf("expected media_estimate input evidence, got %s", row.Tokens)
	}
	if !strings.Contains(row.Tokens, `"cacheRead":{"source":"unknown"}`) || !strings.Contains(row.Tokens, `"cacheCreation":{"source":"unknown"}`) {
		t.Errorf("moderation cache evidence must stay unknown, got %s", row.Tokens)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(row.Meta), &meta); err != nil {
		t.Fatalf("meta json: %v", err)
	}
	if meta["combo"] != "shrn-moderation" {
		t.Errorf("combo = %v, want shrn-moderation", meta["combo"])
	}
	rawDaily, err := repo.GetUsageDaily(time.Now().UTC().Format("2006-01-02"))
	if err != nil {
		t.Fatalf("daily: %v", err)
	}
	var daily map[string]any
	if err := json.Unmarshal([]byte(rawDaily), &daily); err != nil {
		t.Fatalf("daily json: %v", err)
	}
	byKind, _ := daily["byKind"].(map[string]any)
	if byKind["moderation"] == nil {
		t.Errorf("daily byKind missing moderation bucket: %s", rawDaily)
	}
}

func TestHandleAudioTranscriptionsCombo_LogsComboAndEstimatedTokens(t *testing.T) {
	chat.SetUsageWritesSynchronousForTest(true)
	defer chat.SetUsageWritesSynchronousForTest(false)
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"hello world"}`))
	}))
	defer upstream.Close()
	handler, repo, cleanup := setupMediaUsageTrackingDB(t)
	defer cleanup()
	if err := repo.CreateCombo("combo-whisper", "shrn-whisper", "stt", `["openai/whisper-1"]`, "fallback", ""); err != nil {
		t.Fatalf("seed combo: %v", err)
	}
	connData, _ := json.Marshal(map[string]any{"apiKey": "sk-stt", "baseUrl": upstream.URL})
	if _, err := repo.RawDB().Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-stt', 'openai', 'apikey', 'OpenAI STT Test', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(connData)); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "shrn-whisper")
	part, err := mw.CreateFormFile("file", "clip.mp3")
	if err != nil {
		t.Fatalf("form file: %v", err)
	}
	_, _ = part.Write([]byte("ID3 fake audio bytes"))
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/v1/audio/transcriptions", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.HandleAudioTranscriptions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/v1/audio/transcriptions" {
		t.Fatalf("upstream path = %q, want /v1/audio/transcriptions", gotPath)
	}
	rows, err := repo.GetRecentUsageHistory(10)
	if err != nil {
		t.Fatalf("recent usage: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("usageHistory rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Endpoint != "/v1/audio/transcriptions" || row.Model != "whisper-1" || row.PromptTokens <= 0 || row.CompletionTokens <= 0 {
		t.Fatalf("usage row = %+v, want whisper combo with promptTokens>0 and completionTokens>0", row)
	}
	if row.Cost <= 0 {
		t.Errorf("whisper-1 cost = %v, want > 0", row.Cost)
	}
	if !strings.Contains(row.Tokens, `"cached_tokens":0`) {
		t.Errorf("stt cached_tokens must stay 0, got %s", row.Tokens)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(row.Meta), &meta); err != nil {
		t.Fatalf("meta json: %v", err)
	}
	if meta["combo"] != "shrn-whisper" {
		t.Errorf("combo = %v, want shrn-whisper", meta["combo"])
	}
	rawDaily, err := repo.GetUsageDaily(time.Now().UTC().Format("2006-01-02"))
	if err != nil {
		t.Fatalf("daily: %v", err)
	}
	var daily map[string]any
	if err := json.Unmarshal([]byte(rawDaily), &daily); err != nil {
		t.Fatalf("daily json: %v", err)
	}
	byKind, _ := daily["byKind"].(map[string]any)
	stt, _ := byKind["stt"].(map[string]any)
	if stt == nil {
		t.Fatalf("daily byKind missing stt bucket: %s", rawDaily)
	}
	if pt, _ := stt["promptTokens"].(float64); pt <= 0 {
		t.Errorf("daily stt promptTokens = %v, want > 0", stt["promptTokens"])
	}
	if ct, _ := stt["completionTokens"].(float64); ct <= 0 {
		t.Errorf("daily stt completionTokens = %v, want > 0", stt["completionTokens"])
	}
}

func TestExtractMediaUsage_ReportedUpstreamJSON(t *testing.T) {
	cases := []struct {
		name            string
		endpoint        string
		reqBody         string
		respBody        string
		wantPrompt      int
		wantCompletion  int
		wantInReported  bool
		wantOutReported bool
	}{
		{
			name:            "embeddings prompt_tokens",
			endpoint:        "/v1/embeddings",
			reqBody:         `{"model":"text-embedding-3-small","input":"short"}`,
			respBody:        `{"object":"list","data":[],"usage":{"prompt_tokens":42,"total_tokens":42}}`,
			wantPrompt:      42,
			wantCompletion:  0,
			wantInReported:  true,
			wantOutReported: false,
		},
		{
			name:            "stt input_tokens and output_tokens",
			endpoint:        "/v1/audio/transcriptions",
			reqBody:         `{}`,
			respBody:        `{"text":"hi","usage":{"input_tokens":120,"output_tokens":35}}`,
			wantPrompt:      120,
			wantCompletion:  35,
			wantInReported:  true,
			wantOutReported: true,
		},
		{
			name:            "rerank meta billed_units",
			endpoint:        "/v1/rerank",
			reqBody:         `{"model":"rerank-v3.5","query":"test","documents":["a","b"]}`,
			respBody:        `{"results":[],"meta":{"billed_units":{"input_tokens":80}}}`,
			wantPrompt:      80,
			wantCompletion:  0,
			wantInReported:  true,
			wantOutReported: false,
		},
		{
			name:            "gemini usageMetadata",
			endpoint:        "/v1/images/generations",
			reqBody:         `{"model":"gemini-image","prompt":"a cat"}`,
			respBody:        `{"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":25}}`,
			wantPrompt:      50,
			wantCompletion:  25,
			wantInReported:  true,
			wantOutReported: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cap := &mediaRespCapture{}
			cap.record("application/json", []byte(tc.respBody))
			got, inRep, outRep := extractMediaUsage(tc.endpoint, "application/json", []byte(tc.reqBody), cap)
			if got.PromptTokens != tc.wantPrompt || got.CompletionTokens != tc.wantCompletion {
				t.Errorf("usage = (%d, %d), want (%d, %d)", got.PromptTokens, got.CompletionTokens, tc.wantPrompt, tc.wantCompletion)
			}
			if inRep != tc.wantInReported || outRep != tc.wantOutReported {
				t.Errorf("reported = (%v, %v), want (%v, %v)", inRep, outRep, tc.wantInReported, tc.wantOutReported)
			}
		})
	}
}

func TestExtractMediaUsage_BinaryTTSDoesNotBufferPayload(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
	w, r := wrapMediaResponseCapture(rec, req)
	w.Header().Set("Content-Type", "audio/mpeg")
	w.WriteHeader(http.StatusOK)
	audio := bytes.Repeat([]byte{0x49, 0x44, 0x33, 0x00}, 1024) // 4096 bytes
	if _, err := w.Write(audio); err != nil {
		t.Fatalf("write binary audio: %v", err)
	}

	cap := mediaRespCaptureFromRequest(r)
	if cap == nil {
		t.Fatal("expected capture wrapper on request context")
	}
	_, textBytes, totalBytes := cap.snapshot()
	if len(textBytes) != 0 {
		t.Fatalf("binary audio buffered %d bytes in textBuf, want 0", len(textBytes))
	}
	if totalBytes != int64(len(audio)) {
		t.Fatalf("totalBytes = %d, want %d", totalBytes, len(audio))
	}

	reqBody := []byte(`{"model":"tts-1","input":"hello world from binary speech"}`)
	got, inRep, outRep := extractMediaUsage("/v1/audio/speech", "application/json", reqBody, cap)
	if got.PromptTokens <= 0 {
		t.Errorf("TTS PromptTokens = %d, want > 0", got.PromptTokens)
	}
	if got.CompletionTokens != 4 {
		t.Errorf("TTS CompletionTokens = %d, want 4 for 4096 bytes", got.CompletionTokens)
	}
	if inRep || outRep {
		t.Errorf("estimated TTS reported flags = (%v, %v), want (false, false)", inRep, outRep)
	}
}

func TestMediaUsage_PreservesUpstreamReportedCost(t *testing.T) {
	chat.SetUsageWritesSynchronousForTest(true)
	defer chat.SetUsageWritesSynchronousForTest(false)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[],"usage":{"prompt_tokens":100,"total_tokens":100,"cost":0.01234}}`))
	}))
	defer upstream.Close()
	handler, repo, cleanup := setupMediaUsageTrackingDB(t)
	defer cleanup()
	connData, _ := json.Marshal(map[string]any{"apiKey": "sk-emb", "baseUrl": upstream.URL})
	if _, err := repo.RawDB().Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-emb', 'openai', 'apikey', 'OpenAI Emb Test', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(connData)); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	body := `{"model":"openai/text-embedding-3-small","input":"hello embedding cost"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(handlerutil.WithServiceKind(req.Context(), "embeddings"))
	rec := httptest.NewRecorder()
	handler.HandleEmbeddings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	rows, err := repo.GetRecentUsageHistory(10)
	if err != nil {
		t.Fatalf("recent usage: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("usageHistory rows = %d, want 1", len(rows))
	}
	if rows[0].Cost != 0.01234 {
		t.Errorf("upstream reported cost = %v, want 0.01234", rows[0].Cost)
	}
	if rows[0].PromptTokens != 100 {
		t.Errorf("promptTokens = %d, want 100", rows[0].PromptTokens)
	}
	if !strings.Contains(rows[0].Tokens, `"input":{"source":"reported"}`) {
		t.Errorf("expected reported input evidence, got %s", rows[0].Tokens)
	}
}

func TestMediaUsage_GeminiTTSUpstreamUsageMetadataAndCost(t *testing.T) {
	chat.SetUsageWritesSynchronousForTest(true)
	defer chat.SetUsageWritesSynchronousForTest(false)
	handler, repo, cleanup := setupMediaUsageTrackingDB(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(handlerutil.WithServiceKind(req.Context(), "tts"))
	_, r := wrapMediaResponseCapture(rec, req)

	cap := mediaRespCaptureFromRequest(r)
	cap.setFallbackInputText("say hello")
	cap.recordUpstreamUsageJSON([]byte(`{"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":100}}`))

	handler.logMediaUsage(r, "gemini", "gemini-3.1-flash-tts-preview/Kore", "conn-gem", "sk-g", "/v1/audio/speech", 50, nil)

	rows, err := repo.GetRecentUsageHistory(10)
	if err != nil {
		t.Fatalf("recent usage: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("usageHistory rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.PromptTokens != 20 || row.CompletionTokens != 100 {
		t.Fatalf("tokens = (%d, %d), want (20, 100)", row.PromptTokens, row.CompletionTokens)
	}
	if row.Cost <= 0 {
		t.Errorf("gemini-3.1-flash-tts-preview/Kore cost = %v, want > 0", row.Cost)
	}
	if !strings.Contains(row.Tokens, `"input":{"source":"reported"}`) || !strings.Contains(row.Tokens, `"output":{"source":"reported"}`) {
		t.Errorf("expected reported input/output evidence, got %s", row.Tokens)
	}
}
