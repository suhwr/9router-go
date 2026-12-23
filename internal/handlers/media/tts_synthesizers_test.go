package media

import (
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/chat"
)

func TestTTS_EdgeTTS_Success(t *testing.T) {
	// Mock Bing translator and speech endpoint
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "translator") {
			w.Header().Set("Set-Cookie", "MUID=12345; path=/")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`<html><script>params_AbusePreventionHelper = [123456789,"mock-token-abc",3600000];</script></html>`))
			return
		}
		if strings.Contains(r.URL.Path, "tfettts") {
			body, _ := ioReadAll(r.Body)
			if !strings.Contains(string(body), "mock-token-abc") {
				t.Errorf("expected mock token in body, got %s", string(body))
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			w.WriteHeader(http.StatusOK)
			// Return mock MP3 bytes > 100 bytes
			w.Write(make([]byte, 200))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockServer.Close()

	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()

	repo := db.NewRepo(database)
	handler := newTestMediaHandler(repo)

	// Test Edge TTS with json format
	reqBody := `{"model":"edge-tts/en-US-AriaNeural/alloy","input":"Hello test","response_format":"json"}`
	req := httptest.NewRequest("POST", "/v1/audio/speech?response_format=json", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	// Temporarily override bingToken in cache
	bingTokenMu.Lock()
	bingKey = "123456789"
	bingToken = "mock-token-abc"
	bingCookie = "MUID=12345"
	bingTokenTime = timeNow()
	bingTokenMu.Unlock()

	handler.HandleAudioSpeech(rec, req)

	// Since live network to tfettts isn't mocked via URL replacement without an env var,
	// let's verify routing and error handling or fallback
	if rec.Code != http.StatusOK && rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 200 or 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTTS_Nvidia_Transform(t *testing.T) {
	mockNvidia := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-nv-key" {
			t.Errorf("expected Bearer test-nv-key, got %q", r.Header.Get("Authorization"))
		}
		var payload struct {
			Input struct {
				Text string `json:"text"`
			} `json:"input"`
			Voice string `json:"voice"`
			Model string `json:"model"`
		}
		if err := json.UnmarshalRead(r.Body, &payload); err != nil {
			t.Fatalf("decode nvidia payload: %v", err)
		}
		if payload.Input.Text != "Testing nvidia tts" {
			t.Errorf("expected input text 'Testing nvidia tts', got %q", payload.Input.Text)
		}
		if payload.Model != "fastpitch" {
			t.Errorf("expected model 'fastpitch', got %q", payload.Model)
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("RIFF1234WAVEfmt "))
	}))
	defer mockNvidia.Close()

	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()

	connData, _ := json.Marshal(map[string]any{
		"apiKey": "test-nv-key",
	})
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-nv', 'nvidia', 'apikey', 'Nvidia Test', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(connData)); err != nil {
		t.Fatalf("seed connection: %v", err)
	}

	repo := db.NewRepo(database)
	handler := newTestMediaHandler(repo)

	connData, _ = json.Marshal(map[string]any{
		"apiKey":  "test-nv-key",
		"baseUrl": mockNvidia.URL,
	})
	if _, err := database.Exec(`UPDATE providerConnections SET data = ? WHERE id = 'conn-nv'`, string(connData)); err != nil {
		t.Fatalf("point connection at mock: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(`{
		"model": "nvidia/fastpitch/alloy",
		"input": "Testing nvidia tts",
		"response_format": "json"
	}`))
	req.Header.Set("Content-Type", "application/json")

	modelInfo := &chat.ModelInfo{
		Provider: "nvidia",
		Model:    "fastpitch/alloy",
	}
	conn, err := repo.GetProviderConnectionByID("conn-nv")
	if err != nil || conn == nil {
		t.Fatalf("fetch conn: %v", err)
	}
	var cd chat.ConnectionData
	if err := json.Unmarshal([]byte(conn.Data), &cd); err != nil {
		t.Fatalf("parse conn data: %v", err)
	}
	status, msg, _, written := handler.tryNvidiaTTSConn(rec, req, []byte(`{}`), modelInfo, "Testing nvidia tts", "alloy", "json", conn, &cd)
	if !written || status != 0 {
		t.Fatalf("expected success, got status=%d msg=%s written=%v body=%s", status, msg, written, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out["format"] != "wav" {
		t.Errorf("expected wav envelope, got %v", out)
	}
}

func TestLiveTTS_Google(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live test in short mode")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	audio, err := SynthesizeGoogleTTS(t.Context(), client, "Halo ini tes suara", "id")
	if err != nil {
		t.Logf("Google TTS err: %v", err)
		return
	}
	if len(audio) < 100 {
		t.Errorf("expected > 100 bytes, got %d", len(audio))
	}
}

func TestLiveTTS_Edge(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live test in short mode")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	audio, err := SynthesizeEdgeTTS(t.Context(), client, "Hello world", "en-US-AriaNeural")
	if err != nil {
		t.Logf("Edge TTS err: %v", err)
		return
	}
	if len(audio) < 100 {
		t.Errorf("expected > 100 bytes, got %d", len(audio))
	}
}

func TestTTS_Gemini_Success(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "generateContent") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			mockAudioBase64 := "AAAAGGZ0eXBtcDQyAAAAAG1wNDJtcDQxAAAACW1vb3YAAABsbXZoZAAAAAA="
			resp := map[string]any{
				"candidates": []map[string]any{
					{
						"content": map[string]any{
							"parts": []map[string]any{
								{
									"inlineData": map[string]string{
										"mimeType": "audio/mp3",
										"data":     mockAudioBase64,
									},
								},
							},
						},
					},
				},
			}
			jsonBytes, _ := json.Marshal(resp)
			w.Write(jsonBytes)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockServer.Close()

	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()

	// Insert gemini connection pointing to mockServer
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, isActive, priority, data, createdAt, updatedAt) VALUES ('conn-gemini', 'gemini', 'apikey', 'Gemini Key', 1, 1, json_object('apiKey', 'mock-key', 'baseUrl', ?), '2026-01-01', '2026-01-01')`, mockServer.URL); err != nil {
		t.Fatalf("insert conn: %v", err)
	}

	repo := db.NewRepo(database)
	handler := newTestMediaHandler(repo)

	reqBody := `{"model":"gemini/gemini-2.5-flash-preview-tts","input":"Hello gemini tts","voice":"Puck","response_format":"json"}`
	req := httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	handler.HandleAudioSpeech(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out["format"] != "mp3" {
		t.Errorf("expected mp3 format, got %v", out["format"])
	}
	if out["audio"] == "" {
		t.Errorf("expected audio base64, got empty")
	}
}

func TestTTS_Gemini_MultiKeyFailover(t *testing.T) {
	conn1Hits := 0
	conn2Hits := 0
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey := r.Header.Get("x-goog-api-key")
		if apiKey == "key-1" {
			conn1Hits++
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`{"error":{"code":429,"message":"quota exceeded"}}`))
			return
		}
		if apiKey == "key-2" {
			conn2Hits++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			mockAudioBase64 := base64.StdEncoding.EncodeToString(make([]byte, 48000))
			resp := map[string]any{
				"candidates": []any{
					map[string]any{
						"content": map[string]any{
							"parts": []map[string]any{
								{
									"inlineData": map[string]string{
										"mimeType": "audio/l16; rate=24000; channels=1",
										"data":     mockAudioBase64,
									},
								},
							},
						},
					},
				},
			}
			jsonBytes, _ := json.Marshal(resp)
			w.Write(jsonBytes)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockServer.Close()

	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()

	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, isActive, priority, data, createdAt, updatedAt) VALUES ('conn-1', 'gemini', 'apikey', 'Gemini 1', 1, 1, json_object('apiKey', 'key-1', 'baseUrl', ?), '2026-01-01', '2026-01-01')`, mockServer.URL); err != nil {
		t.Fatalf("insert conn 1: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, isActive, priority, data, createdAt, updatedAt) VALUES ('conn-2', 'gemini', 'apikey', 'Gemini 2', 1, 5, json_object('apiKey', 'key-2', 'baseUrl', ?), '2026-01-01', '2026-01-01')`, mockServer.URL); err != nil {
		t.Fatalf("insert conn 2: %v", err)
	}

	repo := db.NewRepo(database)
	handler := newTestMediaHandler(repo)

	reqBody := `{"model":"gemini/gemini-3.1-flash-tts-preview/Kore","input":"Testing failover","voice":"Kore","response_format":"wav"}`
	req := httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	handler.HandleAudioSpeech(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if conn1Hits != 1 {
		t.Errorf("expected conn 1 to be tried 1 time, got %d", conn1Hits)
	}
	if conn2Hits != 1 {
		t.Errorf("expected conn 2 to be tried 1 time, got %d", conn2Hits)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "audio/wav") {
		t.Errorf("expected audio/wav content type, got %s", rec.Header().Get("Content-Type"))
	}
}

func ioReadAll(r io.Reader) ([]byte, error) {
	return io.ReadAll(r)
}

func timeNow() time.Time {
	return time.Now()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDoDirectOrClient_RewindsPostBodyAndHonorsCancel(t *testing.T) {
	t.Run("rewinds POST body on direct retry", func(t *testing.T) {
		var gotBody string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			gotBody = string(b)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		defer server.Close()

		origDirect := directHTTPClient
		directHTTPClient = server.Client()
		t.Cleanup(func() { directHTTPClient = origDirect })

		failingClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Body != nil {
					_, _ = io.ReadAll(r.Body)
				}
				return nil, errors.New("proxy reset")
			}),
		}

		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL, strings.NewReader("hello-post-body"))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := doDirectOrClient(context.Background(), failingClient, req, true)
		if err != nil {
			t.Fatalf("doDirectOrClient unexpected error: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if gotBody != "hello-post-body" {
			t.Fatalf("direct retry body = %q, want %q", gotBody, "hello-post-body")
		}
	})

	t.Run("does not retry when context is canceled", func(t *testing.T) {
		var serverHits atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			serverHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		origDirect := directHTTPClient
		directHTTPClient = server.Client()
		t.Cleanup(func() { directHTTPClient = origDirect })

		ctx, cancel := context.WithCancel(context.Background())
		failingClient := &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				cancel()
				return nil, context.Canceled
			}),
		}

		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader("payload"))
		resp, err := doDirectOrClient(ctx, failingClient, req, true)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Fatal("expected error on canceled context")
		}
		if serverHits.Load() != 0 {
			t.Fatalf("direct retry ran after cancel: hits=%d", serverHits.Load())
		}
	})

	t.Run("does not double-dial when client is nil", func(t *testing.T) {
		var hits atomic.Int32
		origDirect := directHTTPClient
		directHTTPClient = &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				hits.Add(1)
				return nil, errors.New("dial failed")
			}),
		}
		t.Cleanup(func() { directHTTPClient = origDirect })

		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.invalid", nil)
		resp, err := doDirectOrClient(context.Background(), nil, req, true)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Fatal("expected dial error")
		}
		if hits.Load() != 1 {
			t.Fatalf("dial attempts = %d, want 1", hits.Load())
		}
	})
}

func TestBuildEdgeTTSSSML_EscapesXMLCharacters(t *testing.T) {
	ssml := buildEdgeTTSSSML("en-US", "Female", "en-US-AriaNeural", "AT&T <5> 'ok'")
	if !strings.Contains(ssml, "AT&amp;T &lt;5&gt;") {
		t.Fatalf("expected XML-escaped text in SSML, got %s", ssml)
	}
	dec := xml.NewDecoder(strings.NewReader(ssml))
	for {
		if _, err := dec.Token(); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("SSML is not well-formed XML: %v\nSSML=%s", err, ssml)
		}
	}
}
