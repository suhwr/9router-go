package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"9router/proxy/internal/proxy"
)

// The probes take their address from the operator's form or a saved
// connection. The chat path refuses an internal target at dial time; a probe
// that did not could be sent there by a redirect or a changed DNS answer.
func TestProbesRefuseInternalTargetsWithoutOptIn(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKING", "false")
	hits := 0
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{}`))
	}))
	defer internal.Close()

	if _, _, err := validateProbeDo(context.Background(), http.MethodGet, internal.URL, nil, nil); err == nil {
		t.Error("the validation probe reached an internal address")
	}
	if _, _, err := connectionProbeDo(context.Background(), nil, http.MethodGet, internal.URL, nil, nil); err == nil {
		t.Error("the connection test reached an internal address")
	}
	if hits != 0 {
		t.Errorf("internal service was called %d times", hits)
	}

	local := proxy.WithAllowLoopback(context.Background())
	if _, _, err := validateProbeDo(local, http.MethodGet, internal.URL, nil, nil); err != nil {
		t.Errorf("a local-by-design provider must stay reachable: %v", err)
	}
}

func TestHandleTestConnection_LocalVsRemoteLoopback(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKING", "false")
	hits := 0
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer internal.Close()

	repo, cleanup := setupProbeTestDB(t)
	defer cleanup()
	const id = "openai-compatible-loopback-probe"
	data := `{"apiKey":"sk-fake","providerSpecificData":{"baseUrl":"` + internal.URL + `/v1"}}`
	if err := repo.CreateProviderConnectionFull(context.Background(), id, id, "apikey", "LocalNode", nil, data); err != nil {
		t.Fatalf("create connection: %v", err)
	}

	router := setupTestRouter(repo)

	// Remote caller without allowPrivateNetworking must be blocked from loopback.
	remoteReq := httptest.NewRequest(http.MethodPost, "/api/providers/"+id+"/test", nil)
	remoteReq.RemoteAddr = "203.0.113.10:12345"
	remoteRec := httptest.NewRecorder()
	router.ServeHTTP(remoteRec, remoteReq)
	if hits != 0 {
		t.Fatalf("remote caller reached loopback %d times (body: %s)", hits, remoteRec.Body.String())
	}

	// Local caller on the gateway machine stays allowed to test its own loopback node.
	localReq := httptest.NewRequest(http.MethodPost, "/api/providers/"+id+"/test", nil)
	localReq.RemoteAddr = "127.0.0.1:12345"
	localReq.Host = "127.0.0.1:20130"
	localRec := httptest.NewRecorder()
	router.ServeHTTP(localRec, localReq)
	if hits == 0 {
		t.Fatalf("local caller was blocked from loopback (status %d, body: %s)", localRec.Code, localRec.Body.String())
	}
}

func TestHandleGetConnectionUsage_BlocksPrivateBaseURLForRemoteCaller(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKING", "false")
	hits := 0
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer internal.Close()

	repo, cleanup := setupProbeTestDB(t)
	defer cleanup()
	const id = "openrouter-ssrf-usage-test"
	data := `{"apiKey":"sk-fake","providerSpecificData":{"baseUrl":"` + internal.URL + `"}}`
	if err := repo.CreateProviderConnectionFull(context.Background(), id, "openrouter", "apikey", "OR", nil, data); err != nil {
		t.Fatalf("create connection: %v", err)
	}

	router := setupTestRouter(repo)
	remoteReq := httptest.NewRequest(http.MethodGet, "/api/usage/"+id, nil)
	remoteReq.RemoteAddr = "203.0.113.10:12345"
	remoteRec := httptest.NewRecorder()
	router.ServeHTTP(remoteRec, remoteReq)
	if hits != 0 {
		t.Fatalf("remote caller reached loopback via /api/usage %d times (status %d, body: %s)", hits, remoteRec.Code, remoteRec.Body.String())
	}
	if remoteRec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", remoteRec.Code, remoteRec.Body.String())
	}
}
