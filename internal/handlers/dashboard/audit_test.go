package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/audit"
	"9router/proxy/internal/db"
	"github.com/go-chi/chi/v5"
)

func auditTestRecorder(t *testing.T, repo *db.Repo) (rec *audit.Recorder, stop func()) {
	t.Helper()
	rec = audit.New(repo.Audit(), nil, audit.Config{
		Key:             audit.DeriveKey([]byte("test-master-key")),
		DefaultTenantID: db.AuditTenant,
	})
	repo.SetAuditRecorder(rec)
	return rec, func() {
		rec.Stop(3 * time.Second)
		repo.SetAuditRecorder(nil)
	}
}

type auditRow struct {
	ID         string            `json:"id"`
	Action     string            `json:"action"`
	Outcome    string            `json:"outcome"`
	ActorType  string            `json:"actor_type"`
	Method     string            `json:"method"`
	Route      string            `json:"route"`
	StatusCode int               `json:"status_code"`
	ResourceID string            `json:"resource_id"`
	ChainID    string            `json:"chain_id"`
	ChainSeq   int64             `json:"chain_seq"`
	Hash       string            `json:"hash"`
	Details    map[string]string `json:"details"`
}

func doGET(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func post(t *testing.T, h http.Handler, path string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(httptest.NewRecorder(), req)
}

func listAuditRows(t *testing.T, repo *db.Repo) []auditRow {
	t.Helper()
	entries, err := repo.Audit().List(context.Background(), db.AuditFilter{Limit: 500})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	rows := make([]auditRow, 0, len(entries))
	for _, e := range entries {
		details := map[string]string{}
		if e.Detail != "" {
			_ = json.Unmarshal([]byte(e.Detail), &details)
		}
		rows = append(rows, auditRow{
			ID: e.ID, Action: e.Action, Outcome: e.Outcome, ActorType: e.ActorType,
			Method: e.HTTPMethod, Route: e.HTTPRoute, StatusCode: e.StatusCode,
			ResourceID: e.Target, ChainID: e.ChainID, ChainSeq: e.ChainSeq, Hash: e.Hash,
			Details: details,
		})
	}
	// Sort by chain sequence ascending = the order the recorder wrote them.
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j-1].ChainSeq > rows[j].ChainSeq; j-- {
			rows[j-1], rows[j] = rows[j], rows[j-1]
		}
	}
	return rows
}

// TestAuditMiddlewareRecordsMutation verifies the middleware records a POST on
// the dashboard route group: the route pattern, the resource id read from the
// create response, and the JSON field names — never their values.
func TestAuditMiddlewareRecordsMutation(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	rec, stop := auditTestRecorder(t, repo)
	defer stop()

	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	r.Use(AuditMiddleware(repo))
	r.Post("/api/connections", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"conn_abc","name":"deepseek"}`))
	})
	r.Get("/api/audit", h.HandleAuditList)

	req := httptest.NewRequest(http.MethodPost, "/api/connections",
		strings.NewReader(`{"name":"deepseek","data":{"baseUrl":"https://x"}}`))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("create status = %d", rr.Code)
	}
	rec.Flush(context.Background())

	rows := listAuditRows(t, repo)
	if len(rows) != 1 {
		t.Fatalf("expected 1 audit row, got %d", len(rows))
	}
	got := rows[0]
	if got.Action != "connections.create" {
		t.Errorf("action = %q, want connections.create", got.Action)
	}
	if got.ResourceID != "conn_abc" {
		t.Errorf("resource id = %q, want conn_abc (from the create response)", got.ResourceID)
	}
	if got.Method != "POST" || got.Route != "/api/connections" {
		t.Errorf("method/route = %s %s", got.Method, got.Route)
	}
	if got.Outcome != audit.OutcomeSuccess {
		t.Errorf("outcome = %q, want %s", got.Outcome, audit.OutcomeSuccess)
	}
	fields, ok := got.Details["fields"]
	if !ok {
		t.Fatalf("details missing fields: %+v", got.Details)
	}
	if !strings.Contains(fields, "name") || !strings.Contains(fields, "data") {
		t.Errorf("fields = %q, want it to contain name and data", fields)
	}
	if strings.Contains(fields, "deepseek") {
		t.Errorf("fields leaked a value: %q", fields)
	}
}

// TestAuditMiddlewareSkipsPlainGET verifies a plain dashboard GET is not
// recorded, while a sensitive read from the auditedReads set is.
func TestAuditMiddlewareSkipsPlainGET(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	rec, stop := auditTestRecorder(t, repo)
	defer stop()

	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	r.Use(AuditMiddleware(repo))
	r.Get("/api/connections", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`[]`)) })
	r.Get("/api/usage/export", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`[]`)) })
	r.Get("/api/audit", h.HandleAuditList)

	// Plain GET: not recorded.
	doGET(t, r, "/api/connections")
	rec.Flush(context.Background())
	if got := listAuditRows(t, repo); len(got) != 0 {
		t.Fatalf("plain GET should not be recorded, got %d rows", len(got))
	}

	// Sensitive GET: recorded.
	doGET(t, r, "/api/usage/export")
	rec.Flush(context.Background())
	rows := listAuditRows(t, repo)
	if len(rows) != 1 {
		t.Fatalf("sensitive GET should be recorded, got %d rows", len(rows))
	}
	if !strings.HasPrefix(rows[0].Action, "usage.export") {
		t.Errorf("sensitive-read action = %q, want usage.export*", rows[0].Action)
	}
}

// TestAuditVerifyEndpoint verifies GET /api/audit/verify recomputes the chain
// and reports a clean result after a recorded write.
func TestAuditVerifyEndpoint(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	rec, stop := auditTestRecorder(t, repo)
	defer stop()

	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	r.Use(AuditMiddleware(repo))
	r.Post("/api/connections", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"conn_1"}`))
	})
	r.Get("/api/audit/verify", h.HandleAuditVerify)

	post(t, r, "/api/connections")
	rec.Flush(context.Background())

	rr := doGET(t, r, "/api/audit/verify")
	if rr.Code != http.StatusOK {
		t.Fatalf("verify status = %d, body %s", rr.Code, rr.Body.String())
	}
	var rep audit.VerifyReport
	if err := json.Unmarshal(rr.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal verify report: %v", err)
	}
	if !rep.OK {
		t.Errorf("verify ok = false: %+v", rep.Breaks)
	}
	if rep.Entries < 1 {
		t.Errorf("verify entries = %d, want >= 1", rep.Entries)
	}
}

// TestAuditVerifyDisabled returns 503 when no recorder is attached, so an
// operator can tell "auditing is off" from "auditing is on".
func TestAuditVerifyDisabled(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	r.Get("/api/audit/verify", h.HandleAuditVerify)

	rr := doGET(t, r, "/api/audit/verify")
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("verify with no recorder = %d, want 503", rr.Code)
	}
}

// TestAuditStatusEndpoint reports the recorder counters and the retention.
func TestAuditStatusEndpoint(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	_, stop := auditTestRecorder(t, repo)
	defer stop()

	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	r.Get("/api/audit/status", h.HandleAuditStatus)

	rr := doGET(t, r, "/api/audit/status")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	var body struct {
		Stats         audit.Stats `json:"stats"`
		RetentionDays int         `json:"retention_days"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if !body.Stats.Enabled {
		t.Errorf("stats.enabled = false, want true")
	}
	if body.Stats.ChainID == "" {
		t.Errorf("stats.chain_id empty")
	}
}

// TestAuditExportEndpoint streams rows as JSON Lines; the set of actions is
// what is asserted (the two writes share a microsecond, so order is racy).
func TestAuditExportEndpoint(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	rec, stop := auditTestRecorder(t, repo)
	defer stop()

	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	r.Use(AuditMiddleware(repo))
	r.Post("/api/connections", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"conn_1"}`))
	})
	r.Post("/api/plans", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"plan_1"}`))
	})
	r.Get("/api/audit/export", h.HandleAuditExport)

	post(t, r, "/api/connections")
	post(t, r, "/api/plans")
	rec.Flush(context.Background())

	rr := doGET(t, r, "/api/audit/export")
	if rr.Code != http.StatusOK {
		t.Fatalf("export = %d", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "ndjson") {
		t.Errorf("export content-type = %q, want ndjson", ct)
	}
	actions := map[string]bool{}
	lines := 0
	dec := json.NewDecoder(rr.Body)
	for dec.More() {
		var row auditRow
		if err := dec.Decode(&row); err != nil {
			t.Fatalf("decode export line: %v", err)
		}
		lines++
		actions[row.Action] = true
	}
	if lines != 2 {
		t.Fatalf("export lines = %d, want 2", lines)
	}
	if !actions["connections.create"] || !actions["plans.create"] {
		t.Errorf("export actions = %v, want both connections.create and plans.create", actions)
	}
}

// TestAuditListFilters narrows the list by an action prefix.
func TestAuditListFilters(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	rec, stop := auditTestRecorder(t, repo)
	defer stop()

	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	r.Use(AuditMiddleware(repo))
	r.Post("/api/connections", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"c1"}`))
	})
	r.Post("/api/plans", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"p1"}`))
	})
	r.Get("/api/audit", h.HandleAuditList)

	post(t, r, "/api/connections")
	post(t, r, "/api/plans")
	rec.Flush(context.Background())

	rr := doGET(t, r, "/api/audit?action=plans.*")
	if rr.Code != http.StatusOK {
		t.Fatalf("list = %d", rr.Code)
	}
	var body struct {
		Entries []auditRow `json:"entries"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(body.Entries) != 1 {
		t.Fatalf("filtered entries = %d, want 1", len(body.Entries))
	}
	if body.Entries[0].Action != "plans.create" {
		t.Errorf("filtered action = %q, want plans.create", body.Entries[0].Action)
	}
}

func TestAuditFlexibleFilters(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	rec, stop := auditTestRecorder(t, repo)
	defer stop()

	now := time.Now().UTC()
	seed := []audit.Event{
		{
			TenantID: db.AuditTenant, ActorType: audit.ActorDashboard, Action: "auth.denied",
			Outcome: audit.OutcomeDenied, ClientIP: "91.92.49.59", UserAgent: "python-requests/2.31.0",
			Method: http.MethodGet, Route: "/api/settings/database", StatusCode: http.StatusUnauthorized,
			RequestID: "req_scan_01", Time: now.Add(-1 * time.Hour),
		},
		{
			TenantID: db.AuditTenant, ActorType: audit.ActorDashboard, Action: "ip.blocked",
			Outcome: audit.OutcomeDenied, ClientIP: "91.92.40.124", UserAgent: "python-requests/2.31.0",
			Method: http.MethodGet, Route: "/api/keys", StatusCode: http.StatusForbidden,
			RequestID: "req_blk_01", Time: now.Add(-2 * time.Hour),
		},
		{
			TenantID: db.AuditTenant, ActorType: audit.ActorDashboard, Action: "ip.auto_banned",
			Outcome: audit.OutcomeDenied, ClientIP: "103.110.48.81", UserAgent: "curl/8.5.0",
			Method: http.MethodGet, Route: "/api/settings", StatusCode: http.StatusUnauthorized,
			RequestID: "req_ban_01", Time: now.Add(-3 * time.Hour),
		},
		{
			TenantID: db.AuditTenant, ActorType: audit.ActorDashboard, Action: "settings.database.read",
			Outcome: audit.OutcomeSuccess, ClientIP: "140.213.18.31", UserAgent: "Mozilla/5.0 Chrome/159.0",
			Method: http.MethodGet, Route: "/api/settings/database", StatusCode: http.StatusOK,
			RequestID: "req_owner_db", Time: now.Add(-4 * time.Hour),
		},
		{
			TenantID: db.AuditTenant, ActorType: audit.ActorDashboard, Action: "blocked-ips.create",
			Outcome: audit.OutcomeSuccess, ClientIP: "140.213.18.31", UserAgent: "Mozilla/5.0 Chrome/159.0",
			Method: http.MethodPost, Route: "/api/blocked-ips", StatusCode: http.StatusOK,
			RequestID: "req_owner_blk", Time: now.Add(-5 * time.Hour),
		},
		{
			TenantID: db.AuditTenant, ActorType: audit.ActorDashboard, Action: "auth.login",
			Outcome: audit.OutcomeDenied, ClientIP: "198.51.100.7", UserAgent: "curl/8.5.0",
			Method: http.MethodPost, Route: "/api/auth/login", StatusCode: http.StatusUnauthorized,
			RequestID: "req_old_01", Time: now.Add(-72 * time.Hour),
		},
	}
	for _, ev := range seed {
		rec.Record(ev)
	}
	rec.Flush(context.Background())
	// Recorder stamps wall-clock time on Record; backdate req_old_01 directly
	// to test period=24h windowing deterministically.
	if _, err := repo.RawDB().Exec(`UPDATE audit_log SET created_at = ? WHERE request_id = ?`,
		now.Add(-72*time.Hour).UnixMicro(), "req_old_01"); err != nil {
		t.Fatalf("backdate req_old_01: %v", err)
	}

	h := NewDashboardHandler(repo)
	r := chi.NewRouter()
	r.Get("/api/audit", h.HandleAuditList)
	r.Get("/api/audit/export", h.HandleAuditExport)

	queryIDs := func(t *testing.T, path string) []string {
		t.Helper()
		rr := doGET(t, r, path)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s -> %d: %s", path, rr.Code, rr.Body.String())
		}
		var body struct {
			Entries []struct {
				RequestID string `json:"request_id"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		out := make([]string, 0, len(body.Entries))
		for _, e := range body.Entries {
			out = append(out, e.RequestID)
		}
		return out
	}

	assertSet := func(t *testing.T, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		seen := make(map[string]bool, len(got))
		for _, id := range got {
			seen[id] = true
		}
		for _, id := range want {
			if !seen[id] {
				t.Fatalf("got %v, missing %q (want %v)", got, id, want)
			}
		}
	}

	t.Run("multi-action prefix", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?action=auth.*,ip.*"),
			[]string{"req_scan_01", "req_blk_01", "req_ban_01", "req_old_01"})
	})
	t.Run("exclude blocked IP noise", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?outcome=denied&exclude_action=ip.blocked"),
			[]string{"req_scan_01", "req_ban_01", "req_old_01"})
	})
	t.Run("db and sensitive preset matches dotted and bare settings.database*", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?action=settings.database*,vault.*,keys.*,providers.*"),
			[]string{"req_owner_db"})
	})
	t.Run("exact IP match", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?ip=91.92.49.59"), []string{"req_scan_01"})
	})
	t.Run("subnet prefix match with trailing dot or wildcard", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?ip=91.92."), []string{"req_scan_01", "req_blk_01"})
		assertSet(t, queryIDs(t, "/api/audit?ip=103.110.48.*"), []string{"req_ban_01"})
	})
	t.Run("status exact and status class", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?status=401"), []string{"req_scan_01", "req_ban_01", "req_old_01"})
		assertSet(t, queryIDs(t, "/api/audit?status=4xx"), []string{"req_scan_01", "req_blk_01", "req_ban_01", "req_old_01"})
		assertSet(t, queryIDs(t, "/api/audit?status=2XX"), []string{"req_owner_db", "req_owner_blk"})
	})
	t.Run("method and route substring", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?method=post"), []string{"req_owner_blk", "req_old_01"})
		assertSet(t, queryIDs(t, "/api/audit?method=get&route=database"), []string{"req_scan_01", "req_owner_db"})
	})
	t.Run("expanded query searches user_agent and request_id", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?q=python-requests"), []string{"req_scan_01", "req_blk_01"})
		assertSet(t, queryIDs(t, "/api/audit?q=req_owner_blk"), []string{"req_owner_blk"})
	})
	t.Run("period shorthand windows recent rows", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?period=24h&outcome=denied"),
			[]string{"req_scan_01", "req_blk_01", "req_ban_01"})
	})
	t.Run("export honors same flexible filters", func(t *testing.T) {
		rr := doGET(t, r, "/api/audit/export?ip=91.92.&exclude_action=ip.blocked")
		if rr.Code != http.StatusOK {
			t.Fatalf("export status = %d", rr.Code)
		}
		lines := strings.Split(strings.TrimSpace(rr.Body.String()), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], "req_scan_01") {
			t.Fatalf("export body = %q, want only req_scan_01", rr.Body.String())
		}
	})
	t.Run("invalid filters rejected with 400", func(t *testing.T) {
		for _, bad := range []string{
			"/api/audit?method=FOO",
			"/api/audit?status=999",
			"/api/audit?status=abc",
			"/api/audit?status=6xx",
			"/api/audit?action=a,b,c,d,e,f,g,h,i,j,k,l,m,n,o,p,q",
		} {
			if rr := doGET(t, r, bad); rr.Code != http.StatusBadRequest {
				t.Errorf("GET %s -> %d, want 400", bad, rr.Code)
			}
		}
	})
	t.Run("SQLi and LIKE wildcard escaping", func(t *testing.T) {
		assertSet(t, queryIDs(t, "/api/audit?ip=91.92.%25"), nil)
		assertSet(t, queryIDs(t, "/api/audit?q='+OR+1=1--"), nil)
	})
}
