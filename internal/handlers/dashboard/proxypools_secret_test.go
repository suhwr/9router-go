package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/auth"
)

// A proxy password is written once. Reading, editing and backing up a pool must
// neither show it nor lose it.
func TestProxyPasswordIsNeverReturned(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupSettingsTestDB(t)
	defer cleanup()
	router := setupTestRouter(repo)
	storePassword(t, repo, "correct-horse")
	const secretURL = "http://user:s3cret-proxy@proxy.example:8080"
	if _, err := repo.RawDB().Exec(`INSERT INTO proxyPools (id, isActive, testStatus, data, createdAt, updatedAt)
		VALUES ('p1', 1, 'error', ?, 'x', 'x')`,
		`{"name":"One","type":"http","proxyUrl":"`+secretURL+`","lastError":"dial `+secretURL+` failed"}`); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(passwordHeader, "correct-horse")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "s3cret") {
			t.Errorf("%s %s returned the proxy password", method, path)
		}
		return rec.Body.String()
	}
	stored := func() string {
		t.Helper()
		var data string
		if err := repo.RawDB().QueryRow(`SELECT data FROM proxyPools WHERE id = 'p1'`).Scan(&data); err != nil {
			t.Fatal(err)
		}
		return repo.OpenPoolData(data)
	}

	if list := call(http.MethodGet, "/api/proxy-pools", ""); !strings.Contains(list, "user:xxxxx@proxy.example:8080") {
		t.Errorf("the list does not show the pool address: %s", list)
	}
	call(http.MethodPost, "/api/proxy-pools", `{"name":"Two","proxyUrl":"http://u:s3cret-two@other.example:1"}`)

	backup := call(http.MethodGet, "/api/settings/database", "")
	call(http.MethodPost, "/api/settings/database", backup)
	if !strings.Contains(stored(), secretURL) {
		t.Errorf("restoring a web backup lost the password: %s", stored())
	}

	call(http.MethodPut, "/api/proxy-pools/p1", `{"name":"Renamed","proxyUrl":"http://user:xxxxx@proxy.example:8080"}`)
	if !strings.Contains(stored(), secretURL) || !strings.Contains(stored(), "Renamed") {
		t.Errorf("saving the form lost the password: %s", stored())
	}
	call(http.MethodPut, "/api/proxy-pools/p1", `{"proxyUrl":"http://user:xxxxx@attacker.example:8080"}`)
	if strings.Contains(stored(), "s3cret-proxy@attacker") {
		t.Error("the stored password followed the pool to another host")
	}
}
