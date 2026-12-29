package db

import (
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/audit"
)

func TestAuditSummarizeByIPAndQueryPlan(t *testing.T) {
	database, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	if err := EnsureCoreSchema(database); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	repo := NewRepo(database)

	now := time.Now().UTC().Truncate(time.Microsecond)
	entries := []audit.Entry{
		{
			ID: "e1", TenantID: AuditTenant, Actor: "session:aaa", ActorType: audit.ActorDashboard,
			Action: "auth.login", Outcome: audit.OutcomeSuccess, ClientIP: "203.0.113.5",
			UserAgent: "Chrome/120 Linux", HTTPMethod: "POST", HTTPRoute: "/api/auth/login",
			StatusCode: 200, CreatedAt: now.Add(-2 * time.Minute),
		},
		{
			ID: "e2", TenantID: AuditTenant, Actor: "session:aaa", ActorType: audit.ActorDashboard,
			Action: "settings.update", Outcome: audit.OutcomeSuccess, ClientIP: "203.0.113.5",
			UserAgent: "Chrome/120 Linux", HTTPMethod: "PUT", HTTPRoute: "/api/settings",
			StatusCode: 200, CreatedAt: now.Add(-1 * time.Minute),
		},
		{
			ID: "e3", TenantID: AuditTenant, Actor: "", ActorType: audit.ActorDashboard,
			Action: "auth.denied", Outcome: audit.OutcomeDenied, ClientIP: "198.51.100.8",
			UserAgent: "curl/8.5", HTTPMethod: "GET", HTTPRoute: "/api/keys",
			StatusCode: 401, CreatedAt: now,
		},
		{
			ID: "e4", TenantID: AuditTenant, Actor: "", ActorType: audit.ActorDashboard,
			Action: "auth.login", Outcome: audit.OutcomeSuccess, ClientIP: "192.0.2.1",
			UserAgent: "OldBrowser", HTTPMethod: "POST", HTTPRoute: "/api/auth/login",
			StatusCode: 200, CreatedAt: now.Add(-10 * 24 * time.Hour),
		},
	}
	if err := repo.Audit().BatchInsert(t.Context(), entries); err != nil {
		t.Fatalf("batch insert: %v", err)
	}

	got, err := repo.Audit().SummarizeByIP(t.Context(), now.Add(-24*time.Hour), 50)
	if err != nil {
		t.Fatalf("SummarizeByIP: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(got), got)
	}
	if got[0].ClientIP != "198.51.100.8" || got[0].Denied != 1 || got[0].Logins != 0 {
		t.Errorf("row[0] = %+v, want 198.51.100.8 with denied=1 logins=0", got[0])
	}
	if got[1].ClientIP != "203.0.113.5" || got[1].Logins != 1 || got[1].Total != 2 || got[1].Denied != 0 {
		t.Errorf("row[1] = %+v, want 203.0.113.5 with logins=1 total=2 denied=0", got[1])
	}

	// Pin EXPLAIN QUERY PLAN: must use idx_audit_tenant_time, never a full table scan.
	rows, err := repo.RawDB().QueryContext(t.Context(), `
		EXPLAIN QUERY PLAN
		SELECT client_ip, COUNT(*), MAX(created_at)
		FROM audit_log
		WHERE tenant_id = ? AND created_at >= ? AND client_ip <> ''
		GROUP BY client_ip
		ORDER BY MAX(created_at) DESC
		LIMIT ?`, AuditTenant, now.Add(-24*time.Hour).UnixMicro(), 50)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	planText := plan.String()
	if strings.Contains(planText, "SCAN audit_log") || !strings.Contains(planText, "idx_audit_tenant_time") {
		t.Errorf("expected indexed lookup via idx_audit_tenant_time, got plan:\n%s", planText)
	}
}
