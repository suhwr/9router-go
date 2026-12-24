package chat

import (
	"context"
	"net/http"
	"testing"
	"time"

	"9router/proxy/internal/db"
)

func TestLogFailureCountsEveryErrorDurably(t *testing.T) {
	database, cleanup := setupChatTestDB(t)
	defer cleanup()
	repo := db.NewRepo(database)
	h := NewChatHandler(repo)
	dropDailyUsageMemo()
	t.Cleanup(dropDailyUsageMemo)

	const failures = 20
	info := &UsageLogInfo{Provider: "openai", Model: "gpt-4o", Endpoint: "/v1/chat/completions", ConnectionID: "c1", APIKey: "sk-upstream-credential"}
	for range failures {
		h.LogFailure(context.Background(), info, nil,
			&upstreamError{StatusCode: http.StatusInternalServerError, Body: []byte(`{"error":{"message":"boom"}}`)}, 5, []byte(`{}`), nil)
	}
	if !FlushUsageWrites(5 * time.Second) {
		t.Fatal("usage writes did not drain")
	}

	rows, err := repo.GetUsageErrorsSince(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	counted := 0
	for _, row := range rows {
		counted += row.Errors
	}
	if counted != failures {
		t.Errorf("usageErrors = %d, want %d", counted, failures)
	}
	// Failures of one model in one millisecond used to share a primary key.
	var details int
	if err := database.QueryRow(`SELECT COUNT(*) FROM requestDetails`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if details != failures {
		t.Errorf("requestDetails rows = %d, want %d", details, failures)
	}

	raw, err := repo.GetUsageDaily(time.Now().UTC().Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	day := parseDailyData(raw)
	sum := 0
	for _, b := range day.ByApiKey {
		sum += b.Errors
	}
	if sum != failures || day.ByAccount["c1"].Errors != failures || len(day.ByEndpoint) != 1 || day.Requests != failures {
		t.Errorf("daily breakdowns do not add up to %d: %s", failures, raw)
	}
}

func TestDailyUsageReadFailureDoesNotEraseTheDay(t *testing.T) {
	h := newProbeHandler(t)
	key := probeDailyKey(t)
	dropDailyUsageMemo()
	t.Cleanup(dropDailyUsageMemo)
	seedRow(t, h, key, 500)

	conn := h.Repo.RawDB()
	if _, err := conn.Exec(`ALTER TABLE usageDaily RENAME COLUMN data TO hidden`); err != nil {
		t.Fatal(err)
	}
	if got := h.readDailyUsageForUpdate(key); got != nil {
		t.Fatalf("a failed read returned %+v, want nil so the caller does not write it back", got)
	}
	h.upsertDailyUsageError("p", "m", "/v1", "c", "", "500")
	if _, err := conn.Exec(`ALTER TABLE usageDaily RENAME COLUMN hidden TO data`); err != nil {
		t.Fatal(err)
	}
	if got := h.readDailyUsageForUpdate(key).Requests; got != 500 {
		t.Errorf("requests = %d, want the stored 500", got)
	}
}
