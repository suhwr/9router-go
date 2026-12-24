package db

import (
	"context"
	"testing"
	"time"
)

func usageErrorsRepo(t *testing.T) *Repo {
	t.Helper()
	conn, err := OpenDatabase(t.TempDir() + "/errors.sqlite")
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := EnsureCoreSchema(conn); err != nil {
		t.Fatalf("EnsureCoreSchema: %v", err)
	}
	return NewRepo(conn)
}

func sumErrors(t *testing.T, r *Repo, since string) int {
	t.Helper()
	rows, err := r.GetUsageErrorsSince(context.Background(), since)
	if err != nil {
		t.Fatalf("GetUsageErrorsSince: %v", err)
	}
	total := 0
	for _, row := range rows {
		total += row.Errors
	}
	return total
}

func TestUsageErrorsSurviveRequestDetailPruning(t *testing.T) {
	r := usageErrorsRepo(t)
	now := time.Now().UTC()
	key := UsageErrorKey{Provider: "openrouter", Model: "m", ConnectionID: "c", ClientKey: "sk-***1", Endpoint: "/v1/chat/completions"}
	for range 3 {
		if err := r.RecordUsageError(now, key); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a", "b", "c"} {
		if err := r.InsertRequestDetail(id, "openrouter", "m", "c", "error", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.PruneRequestDetails(context.Background(), 24*time.Hour, 1); err != nil {
		t.Fatal(err)
	}
	if got := sumErrors(t, r, now.Format(time.RFC3339)); got != 3 {
		t.Errorf("errors after the diagnostics prune = %d, want 3", got)
	}
}

func TestUsageGroupsCountFailures(t *testing.T) {
	r := usageErrorsRepo(t)
	if err := r.InsertUsageHistory("openai", "gpt", "c", "k", "/v1", 1, 1, 0, "success", 2, "{}", "{}", "sk-***1"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, key := range []UsageErrorKey{
		{Provider: "openai", Model: "gpt", ClientKey: "sk-***1", Endpoint: "/v1"},
		{Provider: "dead", Model: "x", ClientKey: "sk-***2", Endpoint: "/v1"},
		{Provider: "dead", Model: "x"}, // backfilled: no caller known
	} {
		if err := r.RecordUsageError(now, key); err != nil {
			t.Fatal(err)
		}
	}
	since := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	providers, err := r.GetUsageGroupByProviderSince(since)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]int{}
	for _, row := range providers {
		got[row.Provider] = [2]int{row.Requests, row.Errors}
	}
	if got["openai"] != [2]int{2, 1} || got["dead"] != [2]int{2, 2} {
		t.Errorf("provider requests/errors = %v, want openai 2/1 and dead 2/2", got)
	}
	keys, err := r.GetUsageGroupByClientKeySince(since)
	if err != nil {
		t.Fatal(err)
	}
	got = map[string][2]int{}
	for _, row := range keys {
		got[row.ClientKey] = [2]int{row.Requests, row.Errors}
	}
	if len(got) != 2 || got["sk-***1"] != [2]int{2, 1} || got["sk-***2"] != [2]int{1, 1} {
		t.Errorf("key requests/errors = %v, want the two known keys only", got)
	}
}

func TestPruneUsageHistoryPrunesErrorsOnTheSameCutoff(t *testing.T) {
	r := usageErrorsRepo(t)
	now := time.Now()
	for _, age := range []time.Duration{0, 10 * 24 * time.Hour} {
		if err := r.RecordUsageError(now.Add(-age), UsageErrorKey{Provider: "p", Endpoint: "/v1"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.PruneUsageHistory(context.Background(), 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := sumErrors(t, r, ""); got != 1 {
		t.Errorf("errors kept = %d, want only the one inside retention", got)
	}
}

func TestBackfillUsageErrorsKeepsDayTotals(t *testing.T) {
	r := usageErrorsRepo(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.RawDB().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`DELETE FROM _meta WHERE key = ?`, usageErrorsBackfillKey)
	exec(`INSERT INTO usageHistory (timestamp, provider, status) VALUES ('2026-12-23T01:00:00Z', 'p', 'success')`)
	for date, data := range map[string]string{
		"2026-12-22": `{"byModel":{"m|p":{"errors":99,"rawModel":"m","provider":"p"}}}`,
		"2026-12-23": `{"byModel":{"m|p":{"errors":50,"rawModel":"m","provider":"p"},"n|p":{"rawModel":"n","provider":"p"}}}`,
		"2026-12-24": `{"byModel":{"m|p":{"errors":7,"rawModel":"m","provider":"p"}}}`,
	} {
		exec(`INSERT INTO usageDaily (dateKey, data) VALUES (?, ?)`, date, data)
	}
	for range 2 { // the second run must be a no-op
		if err := BackfillUsageErrors(ctx, r.RawDB(), now); err != nil {
			t.Fatal(err)
		}
	}
	if got := sumErrors(t, r, "2026-12-24T00:00:00Z"); got != 7 {
		t.Errorf("today = %d, want 7", got)
	}
	if got := sumErrors(t, r, ""); got != 57 {
		t.Errorf("all days = %d, want 57: 12-22 predates the ledger", got)
	}
	if got := sumErrors(t, r, "2026-12-24T10:00:00Z"); got != 0 {
		t.Errorf("errors placed in the future = %d, want 0", got)
	}
}

func TestRenameUsageErrorsMergesIntoTheNewID(t *testing.T) {
	r := usageErrorsRepo(t)
	now := time.Now()
	for _, provider := range []string{"old", "old", "new"} {
		if err := r.RecordUsageError(now, UsageErrorKey{Provider: provider, Model: "m", Endpoint: "/v1"}); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := r.RawDB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := renameUsageErrors(tx, "old", "new"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rows, err := r.GetUsageErrorsSince(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Provider != "new" || rows[0].Errors != 3 {
		t.Errorf("rows = %+v, want one row under new with 3 errors", rows)
	}
}
