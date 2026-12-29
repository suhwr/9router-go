package chat

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/db"
	internalproxy "9router/proxy/internal/proxy"
)

type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// Vertex takes a raw API key in the query string, and Go writes the whole URL
// into a transport error. That error is the answer the client gets.
func TestVertexTransportFailureDoesNotReturnTheStoredKey(t *testing.T) {
	const key = "AQ.fake-vertex-key-0123456789"
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	clearSeededConns(t, database)
	if _, err := database.Exec(`INSERT INTO providerConnections (id, provider, authType, name, priority, isActive, data, createdAt, updatedAt)
		VALUES ('conn-vx', 'vertex-partner', 'apikey', 'Vertex', 1, 1, ?, '2026-07-18T00:00:00Z', '2026-07-18T00:00:00Z')`,
		`{"apiKey":"`+key+`","providerSpecificData":{"projectId":"proj-test"}}`); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	handler := NewChatHandler(db.NewRepo(database))
	handler.Client = &http.Client{Transport: failingTransport{errors.New("connection refused")}}

	for path, call := range map[string]http.HandlerFunc{
		"/v1/chat/completions": handler.HandleChatCompletions,
		"/v1/messages":         handler.HandleMessages,
	} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(
			`{"model":"vertex-partner/some-model","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		call(rec, req)
		if !strings.Contains(rec.Body.String(), "connection refused") {
			t.Errorf("%s: the request never reached the transport: %d %s", path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), key) {
			t.Errorf("%s: the answer carries the stored provider key", path)
		}
	}
}

// Same for a proxy address the operator mistyped: it holds the proxy password.
func TestUnparseableStrictProxyDoesNotReturnItsPassword(t *testing.T) {
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	handler := NewChatHandler(db.NewRepo(database))
	_, err := handler.GetClientForConnection(&ConnectionData{
		ConnectionProxyEnabled: true,
		ConnectionProxyURL:     "alice:s3cretpass@proxy.example:8080",
		StrictProxy:            true,
	})
	if !errors.Is(err, internalproxy.ErrStrictProxyRequired) {
		t.Fatalf("err = %v, want a strict refusal", err)
	}
	if strings.Contains(err.Error(), "s3cretpass") {
		t.Fatal("the refusal carries the proxy password")
	}
}
