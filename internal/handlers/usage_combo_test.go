package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/db"
)

func TestUsageComboFromMeta(t *testing.T) {
	if got := usageComboFromMeta(`{"provider":"agnes","model":"agnes-3.0-flash","combo":"shrn-lite"}`); got != "shrn-lite" {
		t.Fatalf("combo = %q, want shrn-lite", got)
	}
	if got := usageComboFromMeta(`{"provider":"agnes","model":"agnes-3.0-flash"}`); got != "" {
		t.Fatalf("direct model combo = %q, want empty", got)
	}
	if got := usageComboFromMeta(`not-json`); got != "" {
		t.Fatalf("malformed meta combo = %q, want empty", got)
	}
}

func TestApplyRawAggregate_ByCombo(t *testing.T) {
	agg := newRawAggregate()
	agg.foldRow(db.UsageHistoryRow{
		Provider: "agnes", Model: "agnes-3.0-flash", Timestamp: "2026-10-20T03:30:00Z",
		PromptTokens: 20, CompletionTokens: 8, Cost: 0.002,
		Meta: `{"provider":"agnes","model":"agnes-3.0-flash","combo":"shrn-lite"}`,
	})
	agg.foldRow(db.UsageHistoryRow{
		Provider: "agnes", Model: "agnes-3.0-flash", Timestamp: "2026-10-20T03:31:00Z",
		PromptTokens: 10, CompletionTokens: 5, Cost: 0.001,
		Meta: `{"provider":"agnes","model":"agnes-3.0-flash"}`,
	})
	resp := &UsageStatsResponse{
		ByProvider: make(map[string]ProviderUsageItem),
		ByModel:    make(map[string]ModelUsageItem),
		ByCombo:    make(map[string]ModelUsageItem),
		ByAccount:  make(map[string]AccountUsageItem),
		ByApiKey:   make(map[string]ApiKeyUsageItem),
		ByEndpoint: make(map[string]EndpointUsageItem),
	}
	applyRawAggregate(resp, agg, nil, nil, nil, allUsageStatsViews)
	combo, ok := resp.ByCombo["shrn-lite (combo)"]
	if !ok {
		t.Fatalf("missing combo bucket: %v", resp.ByCombo)
	}
	if combo.Requests != 1 || combo.PromptTokens != 20 || combo.RawModel != "shrn-lite" || combo.Provider != "combo" {
		t.Fatalf("combo bucket = %+v", combo)
	}
	// The direct row remains under its provider/model and is not folded into the combo.
	if got := resp.ByModel["agnes-3.0-flash (agnes)"]; got.Requests != 2 {
		t.Fatalf("direct model requests = %d, want 2", got.Requests)
	}
}

func TestHandleUsageStats_DailyByCombo(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()
	dailyJSON := `{
		"byProvider": {"agnes": {"requests": 5, "promptTokens": 100, "completionTokens": 50, "cost": 0.002}},
		"byCombo": {"shrn-lite|combo": {"requests": 5, "promptTokens": 100, "completionTokens": 50, "cost": 0.002, "rawModel": "shrn-lite", "provider": "combo"}}
	}`
	if _, err := database.Exec(`INSERT INTO usageDaily (dateKey, data) VALUES ('2026-10-14', ?)`, dailyJSON); err != nil {
		t.Fatalf("seed usageDaily: %v", err)
	}
	handler := HandleUsageStats(db.NewRepo(database))
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/usage/stats?period=7d", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"shrn-lite (combo)"`) {
		t.Fatalf("daily combo missing from response: %s", rec.Body.String())
	}
}
