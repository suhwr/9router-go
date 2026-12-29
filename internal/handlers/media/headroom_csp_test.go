package media

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"9router/proxy/internal/db"
	"github.com/go-chi/chi/v5"
)

func TestHandleHeadroomProxyNonDashboardSetsStrictSandboxCSP(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html><script>alert(1)</script></html>"))
	}))
	defer upstream.Close()

	conn, err := db.OpenDatabase(t.TempDir() + "/headroom.sqlite")
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.EnsureCoreSchema(conn); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	repo := db.NewRepo(conn)
	if err := repo.UpdateSettingsRaw(map[string]any{"headroomUrl": upstream.URL}); err != nil {
		t.Fatalf("set headroomUrl: %v", err)
	}

	h := &HeadroomHandler{Repo: repo, Client: upstream.Client()}
	r := chi.NewRouter()
	r.HandleFunc("/api/headroom/proxy/*", h.HandleHeadroomProxy)

	req := httptest.NewRequest(http.MethodGet, "/api/headroom/proxy/raw-report.html", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Errorf("Content-Security-Policy = %q, want strict sandbox CSP", csp)
	}
}
