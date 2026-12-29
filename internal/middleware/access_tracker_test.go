package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"9router/proxy/internal/audit"
	"9router/proxy/internal/db"
)

func setupTrackerRepo(t *testing.T) *db.Repo {
	t.Helper()
	database, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	repo := db.NewRepo(database)
	rec := audit.New(repo.Audit(), nil, audit.Config{
		BufferSize:    64,
		FlushInterval: 10 * time.Millisecond,
		FlushSize:     16,
		Key:           []byte("test-key-0123456789abcdef01234567"),
	})
	repo.SetAuditRecorder(rec)
	t.Cleanup(func() { rec.Stop(time.Second) })
	return repo
}

func TestTrackBackendAccess_CapturesNonLLMAndThrottlesAudit(t *testing.T) {
	repo := setupTrackerRepo(t)
	if _, err := repo.BlockIP("198.51.100.99", "US", "scanner", "admin"); err != nil {
		t.Fatalf("block ip: %v", err)
	}
	tracker := NewAccessTracker()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/keys", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/assets/app.js", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	handler := TrackBackendAccessWith(repo, tracker)(EnforceBlockedIP(repo)(mux))

	send := func(ip, method, target, authHdr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.RemoteAddr = ip + ":12345"
		req.Header.Set("User-Agent", "ProbeBot/1.0")
		if authHdr != "" {
			req.Header.Set("Authorization", authHdr)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Static asset & normal 200 LLM engine traffic must be skipped.
	send("203.0.113.10", http.MethodGet, "/assets/app.js", "")
	send("203.0.113.10", http.MethodPost, "/v1/chat/completions", "Bearer sk-valid")

	// 2. Unauthorized engine call (401) IS captured.
	send("203.0.113.11", http.MethodPost, "/v1/chat/completions", "")

	// 3. Probing 404 with query string must strip query string (no secret leak).
	send("203.0.113.20", http.MethodGet, "/.env?token=super-secret", "")

	// 4. Rapid repeated 401s on /api/keys must be counted in memory, but throttled to 1 audit_log row.
	for range 5 {
		send("203.0.113.30", http.MethodGet, "/api/keys", "")
	}

	// 5. Blocked IP hit must be counted as blockedHits and audited (throttled to 1 row).
	for range 3 {
		rec := send("198.51.100.99", http.MethodGet, "/api/settings", "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("blocked IP got %d, want 403", rec.Code)
		}
	}

	repo.AuditRecorder().Flush(t.Context())
	snap := tracker.Snapshot(20, 20)

	if snap.Totals.UniqueIPs != 4 {
		t.Fatalf("unique IPs = %d, want 4 (static & 200 LLM skipped)", snap.Totals.UniqueIPs)
	}
	if snap.Totals.BlockedHits != 3 {
		t.Errorf("blockedHits = %d, want 3", snap.Totals.BlockedHits)
	}
	if snap.Totals.Denied != 6 {
		t.Errorf("denied = %d, want 6 (5 /api/keys + 1 /v1/chat/completions)", snap.Totals.Denied)
	}
	if snap.Totals.NotFound != 1 {
		t.Errorf("notFound = %d, want 1", snap.Totals.NotFound)
	}
	for _, row := range snap.ByIP {
		if row.IP == "203.0.113.20" {
			if len(row.Paths) != 1 || row.Paths[0] != "/.env" {
				t.Errorf("expected query-stripped path /.env, got %v", row.Paths)
			}
		}
	}

	// Verify permanent audit_log got exactly 1 auth.denied and 1 ip.blocked row (throttled).
	deniedRows, err := repo.Audit().List(t.Context(), db.AuditFilter{Action: "auth.denied"})
	if err != nil {
		t.Fatalf("list auth.denied: %v", err)
	}
	if len(deniedRows) != 1 || deniedRows[0].ClientIP != "203.0.113.30" {
		t.Errorf("auth.denied rows = %+v, want 1 throttled row for 203.0.113.30", deniedRows)
	}
	blockedRows, err := repo.Audit().List(t.Context(), db.AuditFilter{Action: "ip.blocked"})
	if err != nil {
		t.Fatalf("list ip.blocked: %v", err)
	}
	if len(blockedRows) != 1 || blockedRows[0].ClientIP != "198.51.100.99" {
		t.Errorf("ip.blocked rows = %+v, want 1 throttled row for 198.51.100.99", blockedRows)
	}
}

func TestAccessTracker_BoundedMemoryAndConcurrency(t *testing.T) {
	tracker := NewAccessTracker()
	var wg sync.WaitGroup
	base := time.Now()
	for i := range maxTrackedIPs + 50 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ip := fmt.Sprintf("198.51.%d.%d", idx/250, idx%250)
			tracker.Record(base.Add(time.Duration(idx)*time.Millisecond), ip, http.MethodGet, "/probe", "ua", http.StatusNotFound, false)
		}(i)
	}
	wg.Wait()
	snap := tracker.Snapshot(500, 100)
	if snap.Totals.UniqueIPs > maxTrackedIPs {
		t.Fatalf("unique IPs = %d exceeds bound %d", snap.Totals.UniqueIPs, maxTrackedIPs)
	}
	if len(snap.Recent) > maxRecentAccessEvs {
		t.Fatalf("recent len = %d exceeds bound %d", len(snap.Recent), maxRecentAccessEvs)
	}
}
