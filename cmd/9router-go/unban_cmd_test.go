package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/dashboard"
	"9router/proxy/internal/middleware"
)

func TestUnbanCommandListSingleAndAll(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "db", "data.sqlite")
	t.Setenv("DATA_DIR", dir)
	t.Setenv("DATABASE_PATH", dbPath)
	t.Setenv("DATABASE_URL", "")

	database, err := db.OpenDatabase(dbPath)
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	if err := db.EnsureCoreSchema(database); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	repo := db.NewRepo(database)
	if _, err := repo.BlockIP("203.0.113.10", "US", "manual test", "admin"); err != nil {
		t.Fatalf("BlockIP: %v", err)
	}
	if _, err := repo.BlockIP("203.0.113.11", "US", "manual test 2", "admin"); err != nil {
		t.Fatalf("BlockIP 2: %v", err)
	}

	middleware.DefaultAutoBan().Reset()
	t.Cleanup(middleware.DefaultAutoBan().Reset)
	middleware.DefaultAutoBan().RecordLoginLockout("198.51.100.77", time.Now())

	h := dashboard.NewDashboardHandler(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			h.HandleListBlockedIPs(w, r)
		case http.MethodDelete:
			h.HandleUnblockIP(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	defer database.Close()

	// 1. List active bans prints both manual and autoban entries.
	var listOut bytes.Buffer
	if err := runUnban(&listOut, srv.URL, false, nil); err != nil {
		t.Fatalf("runUnban list: %v", err)
	}
	for _, want := range []string{"203.0.113.10", "203.0.113.11", "198.51.100.77", "source=autoban"} {
		if !strings.Contains(listOut.String(), want) {
			t.Errorf("list output missing %q:\n%s", want, listOut.String())
		}
	}

	// 2. Unban single IP clears DB + live auto-ban.
	var singleOut bytes.Buffer
	if err := runUnban(&singleOut, srv.URL, false, []string{"203.0.113.10"}); err != nil {
		t.Fatalf("runUnban single: %v", err)
	}
	blocked, err := repo.IsIPBlocked("203.0.113.10")
	if err != nil || blocked {
		t.Fatalf("203.0.113.10 still blocked: blocked=%v err=%v", blocked, err)
	}

	// 3. Unban --all clears remaining DB rows AND live auto-bans.
	var allOut bytes.Buffer
	if err := runUnban(&allOut, srv.URL, true, nil); err != nil {
		t.Fatalf("runUnban --all: %v", err)
	}
	entries, err := repo.ListBlockedIPs()
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected empty DB blocklist after --all, got %+v err=%v", entries, err)
	}
	if middleware.DefaultAutoBan().IsBanned("198.51.100.77", time.Now()) {
		t.Fatal("expected live auto-ban to be cleared after --all")
	}
}
