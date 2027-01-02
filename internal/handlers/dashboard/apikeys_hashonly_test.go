package dashboard

import (
	"bytes"
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/keikey"
	"9router/proxy/internal/middleware"
)

func TestAPIKeysStoredHashOnlyAndNeverLeak(t *testing.T) {
	authTestEnv(t)
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	h := NewDashboardHandler(repo)

	body := `{"name":"hash-only-test"}`
	req := httptest.NewRequest(http.MethodPost, "/api/keys", bytes.NewReader([]byte(body)))
	req.RemoteAddr = "127.0.0.1:51000"
	req.Host = "127.0.0.1:20130"
	rec := httptest.NewRecorder()
	h.HandleCreateApiKey(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/keys = %d: %s", rec.Code, rec.Body.String())
	}

	var created struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if !strings.HasPrefix(created.Key, "sk-") {
		t.Fatalf("created key = %q, want sk-*", created.Key)
	}

	// Database row must NOT hold plaintext; must hold lookupHash and argon2id keyHash.
	row, err := repo.GetApiKeyByID(created.ID)
	if err != nil || row == nil {
		t.Fatalf("GetApiKeyByID: %v %v", row, err)
	}
	if !db.IsHashedKeyRow(row) {
		t.Fatalf("apiKeys.key stored plaintext %q, want hashed sentinel", row.Key)
	}
	if strings.Contains(row.Key, created.Key) {
		t.Fatalf("apiKeys.key contains plaintext secret")
	}
	if row.LookupHash == nil || *row.LookupHash != keikey.LookupHash(created.Key) {
		t.Fatalf("lookupHash mismatch: got %v", row.LookupHash)
	}
	if row.KeyHash == nil || !keikey.Verify(created.Key, *row.KeyHash) {
		t.Fatalf("argon2id keyHash missing or fails verification")
	}

	// Key authenticates via middleware using lookupHash + argon2id keyHash.
	authHandler := middleware.RequireApiKey(repo)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	apiReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	apiReq.Header.Set("Authorization", "Bearer "+created.Key)
	apiRec := httptest.NewRecorder()
	authHandler.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusOK {
		t.Fatalf("authenticated request with hash-only key = %d, want 200", apiRec.Code)
	}

	// GET /api/keys must never leak the plaintext secret and reports hashOnly=true.
	listReq := httptest.NewRequest(http.MethodGet, "/api/keys", nil)
	listRec := httptest.NewRecorder()
	h.HandleGetApiKeys(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/keys = %d: %s", listRec.Code, listRec.Body.String())
	}
	if strings.Contains(listRec.Body.String(), created.Key) {
		t.Fatalf("GET /api/keys leaked plaintext key")
	}
	var listed []map[string]any
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed) != 1 || listed[0]["hashOnly"] != true || listed[0]["key"] != "" {
		t.Fatalf("listed key = %+v, want hashOnly=true and key=\"\"", listed)
	}
}
