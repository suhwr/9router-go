package dashboard

import (
	"bytes"
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"9router/proxy/internal/db"
)

func TestConnectionRateLimitPolicyAPI(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	router := setupTestRouter(repo)

	const connID = "conn-rl-policy"
	if err := repo.CreateProviderConnectionFull(t.Context(), connID, "requesty", "apikey", "Requesty", nil, `{"apiKey":"sk-x"}`); err != nil {
		t.Fatalf("create connection: %v", err)
	}

	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Update mode + ceiling.
	if rec := do(http.MethodPut, "/api/connections/"+connID, `{"rateLimitMode":"model","rateLimitMaxCooldownSec":30}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT policy: status %d, body %s", rec.Code, rec.Body.String())
	}
	data := readConnectionData(t, repo, connID)
	if data["rateLimitMode"] != "model" {
		t.Errorf("rateLimitMode = %v, want model", data["rateLimitMode"])
	}
	if got, _ := data["rateLimitMaxCooldownSec"].(float64); got != 30 {
		t.Errorf("rateLimitMaxCooldownSec = %v, want 30", data["rateLimitMaxCooldownSec"])
	}

	// GET /api/connections exposes the policy fields.
	req := httptest.NewRequest(http.MethodGet, "/api/connections", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET connections: status %d", rec.Code)
	}
	var rows []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decode connections: %v", err)
	}
	found := false
	for _, row := range rows {
		if row["id"] != connID {
			continue
		}
		found = true
		if row["rateLimitMode"] != "model" {
			t.Errorf("sanitized rateLimitMode = %v, want model", row["rateLimitMode"])
		}
		if got, _ := row["rateLimitMaxCooldownSec"].(float64); got != 30 {
			t.Errorf("sanitized rateLimitMaxCooldownSec = %v, want 30", row["rateLimitMaxCooldownSec"])
		}
	}
	if !found {
		t.Fatalf("connection %s missing from GET /api/connections", connID)
	}

	// Invalid mode and out-of-range ceiling are rejected.
	if rec := do(http.MethodPut, "/api/connections/"+connID, `{"rateLimitMode":"bogus"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid mode status = %d, want 400", rec.Code)
	}
	if rec := do(http.MethodPut, "/api/connections/"+connID, `{"rateLimitMaxCooldownSec":99999}`); rec.Code != http.StatusBadRequest {
		t.Errorf("out-of-range max cooldown status = %d, want 400", rec.Code)
	}

	// Clearing mode and ceiling removes both fields.
	if rec := do(http.MethodPut, "/api/connections/"+connID, `{"rateLimitMode":"","rateLimitMaxCooldownSec":0}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT clear: status %d, body %s", rec.Code, rec.Body.String())
	}
	data = readConnectionData(t, repo, connID)
	if _, ok := data["rateLimitMode"]; ok {
		t.Errorf("rateLimitMode still present after clearing: %v", data["rateLimitMode"])
	}
	if _, ok := data["rateLimitMaxCooldownSec"]; ok {
		t.Errorf("rateLimitMaxCooldownSec still present after clearing: %v", data["rateLimitMaxCooldownSec"])
	}

	// mode=off syncs the legacy ignoreRateLimit flag.
	if rec := do(http.MethodPut, "/api/connections/"+connID, `{"rateLimitMode":"off"}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT off: status %d, body %s", rec.Code, rec.Body.String())
	}
	data = readConnectionData(t, repo, connID)
	if data["rateLimitMode"] != "off" || !db.ConnectionIgnoresRateLimit(mustConnData(t, repo, connID)) {
		t.Errorf("off mode did not sync ignoreRateLimit: %v", data)
	}
}

func mustConnData(t *testing.T, repo *db.Repo, id string) string {
	t.Helper()
	conn, err := repo.GetProviderConnectionByID(id)
	if err != nil || conn == nil {
		t.Fatalf("read %s: %v", id, err)
	}
	return conn.Data
}

func TestProviderNodeRateLimitPolicyPropagates(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	router := setupTestRouter(repo)

	nodeID := "openai-compatible-chat-acme"
	if _, err := repo.CreateProviderNode(nodeID, "openai-compatible", "Acme", `{"prefix":"acme","apiType":"chat","baseUrl":"https://api.acme.test/v1"}`); err != nil {
		t.Fatalf("create node: %v", err)
	}
	if err := repo.CreateProviderConnectionFull(t.Context(), "conn-acme", nodeID, "apikey", "Acme Key", nil,
		`{"apiKey":"sk-acme","providerSpecificData":{"prefix":"acme","apiType":"chat","baseUrl":"https://api.acme.test/v1"}}`); err != nil {
		t.Fatalf("create connection: %v", err)
	}

	body := `{"name":"Acme","prefix":"acme","apiType":"chat","baseUrl":"https://api.acme.test/v1","rateLimitMode":"model","rateLimitMaxCooldownSec":45}`
	req := httptest.NewRequest(http.MethodPut, "/api/provider-nodes/"+nodeID, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT node: status %d, body %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Node struct {
			RateLimitMode           string `json:"rateLimitMode"`
			RateLimitMaxCooldownSec int    `json:"rateLimitMaxCooldownSec"`
		} `json:"node"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Node.RateLimitMode != "model" || resp.Node.RateLimitMaxCooldownSec != 45 {
		t.Errorf("node response policy = (%q, %d), want (model, 45)", resp.Node.RateLimitMode, resp.Node.RateLimitMaxCooldownSec)
	}

	data := readConnectionData(t, repo, "conn-acme")
	if data["rateLimitMode"] != "model" {
		t.Errorf("connection rateLimitMode = %v, want propagated model", data["rateLimitMode"])
	}
	if got, _ := data["rateLimitMaxCooldownSec"].(float64); got != 45 {
		t.Errorf("connection rateLimitMaxCooldownSec = %v, want propagated 45", data["rateLimitMaxCooldownSec"])
	}
}
