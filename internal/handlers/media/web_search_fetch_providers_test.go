package media

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/providers"
)

func TestHandleSearch_BareProvidersNeverFallThroughToOpenAI(t *testing.T) {
	var openAIHits atomic.Int32
	openaiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		openAIHits.Add(1)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"openai 404"}`))
	}))
	defer openaiMock.Close()

	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()
	// Seed an OpenAI connection so any bare provider fallthrough would hit openaiMock.
	seedOpenAIConn(t, database, openaiMock.URL)
	repo := db.NewRepo(database)
	handler := newTestMediaHandler(repo)

	// Unconfigured bare provider alias "pplx" must resolve to perplexity (and report no connection),
	// NEVER falling through to OpenAI.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"model":"pplx","query":"latest ai"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.HandleSearch(rec, req)

	if openAIHits.Load() != 0 {
		t.Fatalf("bare model 'pplx' leaked to OpenAI (%d hits); body=%s", openAIHits.Load(), rec.Body.String())
	}
	if rec.Code != http.StatusNotFound || !strings.Contains(strings.ToLower(rec.Body.String()), "perplexity") {
		t.Fatalf("expected clean no-connection error naming perplexity, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleSearch_GeminiNativeGrounding(t *testing.T) {
	var gotPath, gotAPIKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-goog-api-key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{
				"content": {"parts": [{"text": "Jakarta rainfall is expected today according to BMKG."}]},
				"groundingMetadata": {
					"groundingChunks": [
						{"web": {"uri": "https://bmkg.go.id/cuaca", "title": "BMKG Cuaca"}}
					],
					"groundingSupports": [
						{"segment": {"text": "Jakarta rainfall is expected today", "startIndex": 0, "endIndex": 34}, "groundingChunkIndices": [0]}
					]
				}
			}],
			"usageMetadata": {"totalTokenCount": 88}
		}`))
	}))
	defer upstream.Close()

	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()
	data, _ := json.Marshal(map[string]any{"apiKey": "gem-test-key", "baseUrl": upstream.URL + "/v1beta/openai/chat/completions"})
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt) VALUES
		('conn-gem-search', 'gemini', 'apikey', 'Gemini Key', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`, string(data)); err != nil {
		t.Fatalf("seed gemini conn: %v", err)
	}

	handler := newTestMediaHandler(db.NewRepo(database))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"model":"gemini","query":"cuaca jakarta hari ini"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.HandleSearch(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/v1beta/models/gemini-2.5-flash:generateContent" {
		t.Fatalf("unexpected gemini path: %q", gotPath)
	}
	if gotAPIKey != "gem-test-key" {
		t.Fatalf("expected x-goog-api-key=gem-test-key, got %q", gotAPIKey)
	}

	var resp SearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal SearchResponse: %v", err)
	}
	if resp.Provider != "gemini" || len(resp.Results) != 1 || resp.Results[0].URL != "https://bmkg.go.id/cuaca" {
		t.Fatalf("unexpected gemini search response: %+v", resp)
	}
	if resp.Answer == nil || !strings.Contains(resp.Answer.Text, "BMKG") {
		t.Fatalf("expected grounded answer text, got: %+v", resp.Answer)
	}
}

func TestHandleSearch_BingDuckDuckGoAndSearXNG(t *testing.T) {
	t.Run("bing_rss", func(t *testing.T) {
		var gotQuery, gotFormat string
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query().Get("q")
			gotFormat = r.URL.Query().Get("format")
			w.Header().Set("Content-Type", "text/xml; charset=utf-8")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><rss version="2.0"><channel>
				<item><title>Detik News</title><link>https://www.detik.com/news</link><description>Berita terkini &amp; terpercaya</description><pubDate>Fri, 27 Nov 2026 06:00:00 GMT</pubDate></item>
				<item><title>Kompas</title><link>https://www.kompas.com/</link><description>Berita nasional</description></item>
			</channel></rss>`))
		}))
		defer mock.Close()

		orig := providers.KnownProviders["bing"]
		c := orig
		c.SearchURL = mock.URL
		providers.KnownProviders["bing"] = c
		defer func() { providers.KnownProviders["bing"] = orig }()

		database, cleanup := setupMultimodalTestDB(t)
		defer cleanup()
		handler := newTestMediaHandler(db.NewRepo(database))

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"model":"bing","query":"berita terkini","max_results":1}`))
		req.Header.Set("Content-Type", "application/json")
		handler.HandleSearch(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if gotQuery != "berita terkini" || gotFormat != "rss" {
			t.Fatalf("unexpected bing query=%q format=%q", gotQuery, gotFormat)
		}
		var resp SearchResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Provider != "bing" || len(resp.Results) != 1 || resp.Results[0].Title != "Detik News" || resp.Results[0].Snippet != "Berita terkini & terpercaya" {
			t.Fatalf("unexpected bing response: %+v", resp)
		}
	})

	t.Run("duckduckgo_html_and_challenge", func(t *testing.T) {
		var mode atomic.Int32
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if mode.Load() == 1 {
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`<div class="anomaly-modal">challenge</div>`))
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body>
				<div class="result">
					<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2F">Go Documentation</a>
					<a class="result__snippet">Official Go language docs.</a>
				</div>
			</body></html>`))
		}))
		defer mock.Close()

		orig := providers.KnownProviders["duckduckgo"]
		c := orig
		c.SearchURL = mock.URL
		providers.KnownProviders["duckduckgo"] = c
		defer func() { providers.KnownProviders["duckduckgo"] = orig }()

		database, cleanup := setupMultimodalTestDB(t)
		defer cleanup()
		handler := newTestMediaHandler(db.NewRepo(database))

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"model":"ddg","query":"golang docs"}`))
		req.Header.Set("Content-Type", "application/json")
		handler.HandleSearch(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var resp SearchResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if len(resp.Results) != 1 || resp.Results[0].URL != "https://go.dev/doc/" || resp.Results[0].Snippet != "Official Go language docs." {
			t.Fatalf("unexpected ddg response: %+v", resp)
		}

		// Bot challenge returns clean 503 without attempting bypass
		mode.Store(1)
		rec2 := httptest.NewRecorder()
		req2 := httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"model":"duckduckgo","query":"golang"}`))
		req2.Header.Set("Content-Type", "application/json")
		handler.HandleSearch(rec2, req2)
		if rec2.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on DDG bot challenge, got %d: %s", rec2.Code, rec2.Body.String())
		}
	})

	t.Run("searxng_json", func(t *testing.T) {
		var gotQ, gotFmt string
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQ = r.URL.Query().Get("q")
			gotFmt = r.URL.Query().Get("format")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"title":"SearX Result","url":"https://searx.example/1","content":"Local metasearch snippet","engine":"bing"}]}`))
		}))
		defer mock.Close()

		orig := providers.KnownProviders["searxng"]
		c := orig
		c.SearchURL = mock.URL + "/search"
		providers.KnownProviders["searxng"] = c
		defer func() { providers.KnownProviders["searxng"] = orig }()

		database, cleanup := setupMultimodalTestDB(t)
		defer cleanup()
		handler := newTestMediaHandler(db.NewRepo(database))

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"model":"searxng","query":"open source llm"}`))
		req.Header.Set("Content-Type", "application/json")
		handler.HandleSearch(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if gotQ != "open source llm" || gotFmt != "json" {
			t.Fatalf("unexpected searxng params q=%q format=%q", gotQ, gotFmt)
		}
		var resp SearchResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Provider != "searxng" || len(resp.Results) != 1 || resp.Results[0].Title != "SearX Result" {
			t.Fatalf("unexpected searxng response: %+v", resp)
		}
	})
}

func TestHandleWebFetch_DirectAndKeylessJinaReader(t *testing.T) {
	t.Run("direct_markdown_extraction", func(t *testing.T) {
		page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Shiroine News</title><style>.hidden{}</style><script>alert(1)</script></head><body><h1>Headline Today</h1><p>First paragraph with <a href="https://example.com/more">details</a>.</p><ul><li>Item A</li><li>Item B</li></ul></body></html>`))
		}))
		defer page.Close()

		database, cleanup := setupMultimodalTestDB(t)
		defer cleanup()
		handler := newTestMediaHandler(db.NewRepo(database))

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/web/fetch", strings.NewReader(`{"model":"direct","url":"`+page.URL+`","format":"markdown"}`))
		req.Header.Set("Content-Type", "application/json")
		handler.HandleWebFetch(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var resp map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp["title"] != "Shiroine News" {
			t.Fatalf("expected title 'Shiroine News', got %v", resp["title"])
		}
		content, _ := resp["content"].(string)
		if !strings.Contains(content, "# Headline Today") || !strings.Contains(content, "[details](https://example.com/more)") || strings.Contains(content, "alert(1)") {
			t.Fatalf("unexpected extracted markdown: %q", content)
		}
	})

	t.Run("jina_reader_keyless_strips_gateway_auth_header", func(t *testing.T) {
		var gotMethod, gotAuth, gotAccept, gotRespondWith string
		jinaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotAuth = r.Header.Get("Authorization")
			gotAccept = r.Header.Get("Accept")
			gotRespondWith = r.Header.Get("x-respond-with")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":200,"data":{"title":"Example","content":"Jina extracted content"}}`))
		}))
		defer jinaMock.Close()

		orig := providers.KnownProviders["jina-reader"]
		c := orig
		c.FetchURL = jinaMock.URL
		c.BaseURL = jinaMock.URL
		providers.KnownProviders["jina-reader"] = c
		defer func() { providers.KnownProviders["jina-reader"] = orig }()

		database, cleanup := setupMultimodalTestDB(t)
		defer cleanup()
		handler := newTestMediaHandler(db.NewRepo(database))

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/web/fetch", strings.NewReader(`{"model":"jina-reader","url":"https://example.com","format":"markdown"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-9router-gateway-key")
		handler.HandleWebFetch(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if gotMethod != http.MethodPost {
			t.Fatalf("expected POST to jina-reader, got %s", gotMethod)
		}
		if gotAuth != "" {
			t.Fatalf("keyless jina-reader must NOT leak gateway Authorization header, got %q", gotAuth)
		}
		if gotAccept != "application/json" || gotRespondWith != "markdown" {
			t.Fatalf("expected Accept=application/json & x-respond-with=markdown, got accept=%q respond=%q", gotAccept, gotRespondWith)
		}
	})
}

func TestHandleSearch_SearchComboFallsBackToNoAuthBing(t *testing.T) {
	bingMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0"><channel><item><title>Combo Fallback Hit</title><link>https://example.com/fb</link><description>Fallback worked</description></item></channel></rss>`))
	}))
	defer bingMock.Close()

	orig := providers.KnownProviders["bing"]
	c := orig
	c.SearchURL = bingMock.URL
	providers.KnownProviders["bing"] = c
	defer func() { providers.KnownProviders["bing"] = orig }()

	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()
	if _, err := database.Exec(`CREATE TABLE IF NOT EXISTS combos (
		id TEXT PRIMARY KEY,
		name TEXT UNIQUE,
		models TEXT,
		strategy TEXT DEFAULT 'fallback',
		kind TEXT,
		createdAt TEXT,
		updatedAt TEXT
	)`); err != nil {
		t.Fatalf("create combos table: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO combos (id, name, kind, models, createdAt, updatedAt) VALUES
		('combo-search-1', 'search-combo', 'webSearch', '["gemini/search","bing/search"]', '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`); err != nil {
		t.Fatalf("seed search-combo: %v", err)
	}

	handler := newTestMediaHandler(db.NewRepo(database))
	rec := httptest.NewRecorder()
	// gemini has no connection -> combo must seamlessly fail over to keyless bing/search
	req := httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"query":"combo test"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.HandleSearch(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 via search-combo fallback to bing, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp SearchResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Provider != "bing" || len(resp.Results) != 1 || resp.Results[0].Title != "Combo Fallback Hit" {
		t.Fatalf("unexpected combo fallback response: %+v", resp)
	}
}

func TestHandleSearch_SearchComboHonorsRoundRobinStrategy(t *testing.T) {
	bingMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0"><channel><item><title>Bing Hit</title><link>https://example.com/b</link><description>bing</description></item></channel></rss>`))
	}))
	defer bingMock.Close()

	ddgMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><div class="result"><a class="result__a" href="https://example.com/d">DDG Hit</a><a class="result__snippet">ddg</a></div></body></html>`))
	}))
	defer ddgMock.Close()

	origBing := providers.KnownProviders["bing"]
	cBing := origBing
	cBing.SearchURL = bingMock.URL
	providers.KnownProviders["bing"] = cBing
	defer func() { providers.KnownProviders["bing"] = origBing }()

	origDDG := providers.KnownProviders["duckduckgo"]
	cDDG := origDDG
	cDDG.SearchURL = ddgMock.URL
	providers.KnownProviders["duckduckgo"] = cDDG
	defer func() { providers.KnownProviders["duckduckgo"] = origDDG }()

	database, cleanup := setupMultimodalTestDB(t)
	defer cleanup()
	if err := db.EnsureCoreSchema(database); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO combos (id, name, kind, models, createdAt, updatedAt) VALUES
		('combo-rr-search', 'search-combo', 'webSearch', '["bing/search","duckduckgo/search"]', '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`); err != nil {
		t.Fatalf("seed search-combo: %v", err)
	}
	repo := db.NewRepo(database)
	if err := repo.SetComboStrategy("search-combo", db.ComboStrategy{Strategy: "round-robin"}); err != nil {
		t.Fatalf("SetComboStrategy: %v", err)
	}

	handler := newTestMediaHandler(repo)

	var seen []string
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"query":"rr test"}`))
		req.Header.Set("Content-Type", "application/json")
		handler.HandleSearch(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d expected 200, got %d: %s", i+1, rec.Code, rec.Body.String())
		}
		var resp SearchResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		seen = append(seen, resp.Provider)
	}

	if len(seen) != 2 || seen[0] == seen[1] {
		t.Fatalf("expected round-robin search-combo to rotate across [bing, duckduckgo], got %v", seen)
	}
}
