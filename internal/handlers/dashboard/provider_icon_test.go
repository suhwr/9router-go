package dashboard

import (
	"bytes"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"9router/proxy/internal/handlerutil"
)

func httpResp(status int, ct string, body []byte) *http.Response {
	h := make(http.Header)
	if ct != "" {
		h.Set("Content-Type", ct)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func TestCatalogDomainIcons_AllAssetsExist(t *testing.T) {
	seen := map[string]bool{"/providers/ollama-local.png": true}
	for _, entry := range catalogDomainIcons {
		seen[entry.asset] = true
	}
	for asset := range seen {
		rel := strings.TrimPrefix(asset, "/")
		p := filepath.Join("..", "..", "..", "web", "public", rel)
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() == 0 {
			t.Errorf("mapped catalog asset %q missing on disk (%s): %v", asset, p, err)
		}
	}
}

func TestMatchCatalogProviderIcon(t *testing.T) {
	cases := []struct {
		url  string
		want string
	}{
		{"https://openrouter.ai/api/v1", "/providers/openrouter.png"},
		{"https://api.deepseek.com/v1", "/providers/deepseek.png"},
		{"https://sub.api.groq.com/openai/v1", "/providers/groq.png"},
		{"http://localhost:11434/v1", "/providers/ollama-local.png"},
		{"https://api.custom-vendor.example/v1", ""},
	}
	for _, tc := range cases {
		if got := matchCatalogProviderIcon(tc.url); got != tc.want {
			t.Errorf("matchCatalogProviderIcon(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

func TestProviderIconCandidateOrigins(t *testing.T) {
	got := providerIconCandidateOrigins("https://api.vendor.com/v1")
	want := []string{"https://api.vendor.com", "https://vendor.com", "https://www.vendor.com"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("subdomain origins = %v, want %v", got, want)
	}

	gotID := providerIconCandidateOrigins("https://api.vendor.co.id/v1")
	if !strings.Contains(strings.Join(gotID, ","), "https://vendor.co.id") {
		t.Errorf("expected co.id apex in %v", gotID)
	}

	// Public suffix multi-tenant domain must not walk up to vercel.app.
	gotPaaS := providerIconCandidateOrigins("https://my-proxy.vercel.app/v1")
	if strings.Join(gotPaaS, ",") != "https://my-proxy.vercel.app" {
		t.Errorf("PaaS origins = %v, want only https://my-proxy.vercel.app", gotPaaS)
	}

	gotLocal := providerIconCandidateOrigins("http://127.0.0.1:8000/v1")
	if strings.Join(gotLocal, ",") != "http://127.0.0.1:8000" {
		t.Errorf("IP origins = %v, want only http://127.0.0.1:8000", gotLocal)
	}
}

func TestDetectImageAsset(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00}
	if ext, ct, ok := detectImageAsset(pngBytes); !ok || ext != ".png" || ct != "image/png" {
		t.Errorf("PNG = (%q, %q, %v)", ext, ct, ok)
	}

	svgBytes := []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`)
	if ext, ct, ok := detectImageAsset(svgBytes); !ok || ext != ".svg" || ct != "image/svg+xml" {
		t.Errorf("SVG = (%q, %q, %v)", ext, ct, ok)
	}

	if _, _, ok := detectImageAsset([]byte(`<!doctype html><html><body>SPA</body></html>`)); ok {
		t.Error("HTML catch-all page should be rejected as non-image")
	}
	if _, _, ok := detectImageAsset([]byte(`{"error":"not found"}`)); ok {
		t.Error("JSON payload should be rejected as non-image")
	}
}

func TestHandleDetectProviderNodeIcon_ClimbsToApexAndPrefersHD(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	prevAssert := iconAssertPublicURL
	iconAssertPublicURL = func(raw string) error {
		if raw == "https://api.vendor.test" || raw == "https://vendor.test" ||
			strings.HasPrefix(raw, "https://api.vendor.test/") || strings.HasPrefix(raw, "https://vendor.test/") {
			return nil
		}
		return handlerutil.AssertPublicURL(raw)
	}
	t.Cleanup(func() { iconAssertPublicURL = prevAssert })
	repo, cleanup := setupNodeTestDB(t)
	defer cleanup()

	svgLogo := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64"/></svg>`)
	icoBytes := []byte{0, 0, 1, 0, 1, 0, 16, 16, 0, 0, 1, 0, 32, 0, 0, 0, 0, 0}

	h := NewDashboardHandler(repo)
	h.iconClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://api.vendor.test/", "https://api.vendor.test/favicon.ico":
				return httpResp(http.StatusNotFound, "application/json", []byte(`{"error":"no ui"}`)), nil
			case "https://vendor.test/":
				htmlDoc := `<!doctype html><html><head>
					<link rel="shortcut icon" href="/favicon.ico">
					<link rel="icon" href="http://127.0.0.1:20128/secret.png">
					<link rel="icon" href="/spa-trap.png">
					<link rel="icon" type="image/svg+xml" href="/assets/brand.svg">
				</head><body>ok</body></html>`
				return httpResp(http.StatusOK, "text/html", []byte(htmlDoc)), nil
			case "https://vendor.test/spa-trap.png":
				// Broken SPA serving HTML with 200 OK; must be skipped if requested.
				return httpResp(http.StatusOK, "text/html", []byte("<!doctype html><html></html>")), nil
			case "https://vendor.test/favicon.ico":
				return httpResp(http.StatusOK, "image/x-icon", icoBytes), nil
			case "https://vendor.test/assets/brand.svg":
				return httpResp(http.StatusOK, "image/svg+xml", svgLogo), nil
			default:
				return httpResp(http.StatusNotFound, "text/plain", nil), nil
			}
		}),
	}
	router := setupTestRouterWith(repo, h)

	const nodeID = "openai-compatible-chat-vendor"
	if _, err := repo.CreateProviderNode(nodeID, "openai-compatible", "Vendor", `{"prefix":"vnd","apiType":"chat","baseUrl":"https://api.vendor.test/v1"}`); err != nil {
		t.Fatalf("seed node: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/provider-nodes/"+nodeID+"/icon/detect", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST icon detect = %d: %s", rec.Code, rec.Body.String())
	}

	var out struct {
		Detected bool                 `json:"detected"`
		Source   string               `json:"source"`
		IconURL  string               `json:"iconUrl"`
		Node     ProviderNodeResponse `json:"node"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !out.Detected || out.Source != "fetched" {
		t.Fatalf("unexpected detect result: %+v", out)
	}
	if !strings.HasPrefix(out.IconURL, "/api/provider-nodes/"+nodeID+"/icon?v=") {
		t.Fatalf("iconUrl = %q, want cached icon endpoint", out.IconURL)
	}
	if out.Node.CustomIconURL != "" || out.Node.IconCheckedAt == "" {
		t.Fatalf("unexpected node fields: %+v", out.Node)
	}

	// Serve cached SVG with CSP sandbox and nosniff.
	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, out.IconURL, nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET cached icon = %d: %s", getRec.Code, getRec.Body.String())
	}
	if ct := getRec.Header().Get("Content-Type"); !strings.Contains(ct, "image/svg+xml") {
		t.Errorf("Content-Type = %q, want image/svg+xml", ct)
	}
	if csp := getRec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Errorf("Content-Security-Policy = %q, want sandbox", csp)
	}
	if getRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", getRec.Header().Get("X-Content-Type-Options"))
	}
	if !bytes.Equal(getRec.Body.Bytes(), svgLogo) {
		t.Errorf("served icon bytes mismatch")
	}

	// Editing name preserves detected icon; renaming suffix migrates cache & URL.
	putReq := httptest.NewRequest(http.MethodPut, "/api/provider-nodes/"+nodeID, strings.NewReader(`{"name":"Vendor Renamed","prefix":"vnd","apiType":"chat","baseUrl":"https://api.vendor.test/v1","urlSuffix":"vendor2"}`))
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT rename = %d: %s", putRec.Code, putRec.Body.String())
	}
	var updatedOut struct {
		Node ProviderNodeResponse `json:"node"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &updatedOut); err != nil {
		t.Fatalf("decode PUT: %v", err)
	}
	const renamedID = "openai-compatible-chat-vendor2"
	if updatedOut.Node.ID != renamedID || !strings.HasPrefix(updatedOut.Node.IconURL, "/api/provider-nodes/"+renamedID+"/icon?v=") {
		t.Fatalf("rename failed to carry icon: %+v", updatedOut.Node)
	}

	// Changing baseUrl clears stale detected icon and cache.
	basePutReq := httptest.NewRequest(http.MethodPut, "/api/provider-nodes/"+renamedID, strings.NewReader(`{"name":"Vendor Renamed","prefix":"vnd","apiType":"chat","baseUrl":"https://api.other.test/v1"}`))
	basePutRec := httptest.NewRecorder()
	router.ServeHTTP(basePutRec, basePutReq)
	if basePutRec.Code != http.StatusOK {
		t.Fatalf("PUT baseUrl change = %d: %s", basePutRec.Code, basePutRec.Body.String())
	}
	var baseUpdatedOut struct {
		Node ProviderNodeResponse `json:"node"`
	}
	if err := json.Unmarshal(basePutRec.Body.Bytes(), &baseUpdatedOut); err != nil {
		t.Fatalf("decode base PUT: %v", err)
	}
	if baseUpdatedOut.Node.IconURL != "" || baseUpdatedOut.Node.IconCheckedAt != "" {
		t.Fatalf("expected stale detected icon cleared on baseUrl change: %+v", baseUpdatedOut.Node)
	}
}

func TestDetectProviderNodeIcon_ManifestFallbackAndRejectsSSRF(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	repo, cleanup := setupNodeTestDB(t)
	defer cleanup()

	pngHD := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 1}
	h := NewDashboardHandler(repo)
	h.iconClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://manifest.test/":
				return httpResp(http.StatusOK, "text/html", []byte(`<html><head>
					<link rel="icon" href="http://169.254.169.254/latest/meta-data">
					<link rel="manifest" href="/site.webmanifest">
				</head></html>`)), nil
			case "https://manifest.test/site.webmanifest":
				return httpResp(http.StatusOK, "application/manifest+json", []byte(`{"icons":[{"src":"/icons/192.png","sizes":"192x192","type":"image/png"}]}`)), nil
			case "https://manifest.test/icons/192.png":
				return httpResp(http.StatusOK, "image/png", pngHD), nil
			default:
				return httpResp(http.StatusNotFound, "text/plain", nil), nil
			}
		}),
	}
	router := setupTestRouterWith(repo, h)

	const nodeID = "anthropic-compatible-manifest"
	if _, err := repo.CreateProviderNode(nodeID, "anthropic-compatible", "Manifest Node", `{"prefix":"mnf","baseUrl":"https://manifest.test/v1"}`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/provider-nodes/"+nodeID+"/icon/detect", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Detected bool   `json:"detected"`
		IconURL  string `json:"iconUrl"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.Detected || !strings.HasPrefix(out.IconURL, "/api/provider-nodes/"+nodeID+"/icon?v=") {
		t.Fatalf("expected manifest 192px icon cached, got %+v", out)
	}
}

func TestProviderNode_CustomIconValidation(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	repo, cleanup := setupNodeTestDB(t)
	defer cleanup()
	router := setupTestRouter(repo)

	badReq := httptest.NewRequest(http.MethodPost, "/api/provider-nodes", strings.NewReader(`{
		"name": "Bad Icon",
		"prefix": "badic",
		"type": "openai-compatible",
		"baseUrl": "https://api.example.com/v1",
		"customIconUrl": "javascript:alert(1)"
	}`))
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for javascript: customIconUrl, got %d: %s", badRec.Code, badRec.Body.String())
	}

	okReq := httptest.NewRequest(http.MethodPost, "/api/provider-nodes", strings.NewReader(`{
		"name": "Custom Icon",
		"prefix": "cic",
		"type": "openai-compatible",
		"baseUrl": "https://api.example.com/v1",
		"customIconUrl": "/providers/groq.png"
	}`))
	okRec := httptest.NewRecorder()
	router.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for valid customIconUrl, got %d: %s", okRec.Code, okRec.Body.String())
	}
	var created struct {
		Node ProviderNodeResponse `json:"node"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.Node.CustomIconURL != "/providers/groq.png" || created.Node.IconURL != "/providers/groq.png" {
		t.Fatalf("unexpected custom icon fields: %+v", created.Node)
	}
}
