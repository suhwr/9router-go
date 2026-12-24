package handlers

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"9router/proxy/internal/db"
)

func TestUsageStats_CalculatesSuccessRate(t *testing.T) {
	resetUsageWindowCache()
	t.Cleanup(resetUsageWindowCache)

	database, cleanup := setupTestDB(t)
	defer cleanup()
	repo := db.NewRepo(database)

	// Seed 3 successful requests in usageHistory and 1 failure in usageErrors.
	for i := 0; i < 3; i++ {
		if err := repo.InsertUsageHistory("openai", "gpt-4o", "c1", "sk-1", "/v1/chat/completions", 10, 10, 0.01, "success", 20, "{}", "{}"); err != nil {
			t.Fatalf("insert success: %v", err)
		}
	}
	if err := repo.RecordUsageError(time.Now(), db.UsageErrorKey{
		Provider: "openai", Model: "gpt-4o", ConnectionID: "c1", APIKey: "sk-1", Endpoint: "/v1/chat/completions",
	}); err != nil {
		t.Fatalf("insert error: %v", err)
	}

	handler := HandleUsageStats(repo)
	req := httptest.NewRequest(http.MethodGet, "/api/usage/stats?period=24h", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body: %s)", rec.Code, rec.Body.String())
	}

	var resp UsageStatsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	if resp.TotalRequests != 4 {
		t.Errorf("expected 4 total requests, got %d", resp.TotalRequests)
	}
	if resp.TotalErrors != 1 {
		t.Errorf("expected 1 total error, got %d", resp.TotalErrors)
	}
	if resp.SuccessRate == nil || *resp.SuccessRate != 75.0 {
		t.Errorf("expected 75%% success rate, got %v", resp.SuccessRate)
	}
	// Every breakdown must add up to the total beside it.
	for _, k := range resp.ByApiKey {
		if k.Requests != 4 || k.Errors != 1 {
			t.Errorf("byApiKey = %d requests, %d errors, want 4 and 1", k.Requests, k.Errors)
		}
	}
	if len(resp.ByModel) != 1 || len(resp.ByAccount) != 1 || len(resp.ByApiKey) != 1 || len(resp.ByEndpoint) != 1 {
		t.Errorf("a failure opened its own bucket: %+v", resp)
	}
}

func TestUsageStats_DailyWindowsIncludeErrorsInSuccessRate(t *testing.T) {
	resetUsageWindowCache()
	t.Cleanup(resetUsageWindowCache)

	database, cleanup := setupTestDB(t)
	defer cleanup()
	repo := db.NewRepo(database)

	today := time.Now().UTC().Format("2006-01-02")
	// In usageDaily, requests already includes errors (upsertDailyUsageError increments both).
	// Seed 100 total attempts with 20 errors => 80 successful => 80.0% success rate.
	dayJSON := `{"byProvider":{"openai":{"requests":100,"errors":20,"promptTokens":1000,"completionTokens":500,"cost":1.25}}}`
	if err := repo.UpsertUsageDaily(today, dayJSON); err != nil {
		t.Fatalf("upsert daily usage: %v", err)
	}

	handler := HandleUsageStats(repo)
	for _, period := range []string{"7d", "30d", "month"} {
		t.Run(period, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/usage/stats?period="+period, nil)
			rec := httptest.NewRecorder()
			handler(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d (body: %s)", rec.Code, rec.Body.String())
			}
			var resp UsageStatsResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if resp.TotalRequests != 100 {
				t.Errorf("period=%s: expected 100 total requests, got %d", period, resp.TotalRequests)
			}
			if resp.TotalErrors != 20 {
				t.Errorf("period=%s: expected 20 total errors, got %d", period, resp.TotalErrors)
			}
			if resp.SuccessRate == nil || *resp.SuccessRate != 80.0 {
				t.Errorf("period=%s: expected 80.0%% success rate, got %v", period, resp.SuccessRate)
			}
		})
	}
}

func TestUsageStats_MonthReadsAllDaysInCurrentMonthAndExcludesPriorMonth(t *testing.T) {
	resetUsageWindowCache()
	t.Cleanup(resetUsageWindowCache)

	database, cleanup := setupTestDB(t)
	defer cleanup()
	repo := db.NewRepo(database)

	now := time.Now()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	priorMonthDay := monthStart.AddDate(0, 0, -1).Format("2006-01-02")
	firstOfMonth := monthStart.Format("2006-01-02")
	today := now.Format("2006-01-02")

	// Prior month row must be excluded from period=month.
	if err := repo.UpsertUsageDaily(priorMonthDay, `{"byProvider":{"openai":{"requests":500,"errors":50,"promptTokens":5000}}}`); err != nil {
		t.Fatalf("upsert prior month: %v", err)
	}
	// Earlier in the current month (1st).
	if err := repo.UpsertUsageDaily(firstOfMonth, `{"byProvider":{"openai":{"requests":200,"errors":10,"promptTokens":2000}}}`); err != nil {
		t.Fatalf("upsert 1st of month: %v", err)
	}
	wantRequests := 200
	wantErrors := 10
	if today != firstOfMonth {
		if err := repo.UpsertUsageDaily(today, `{"byProvider":{"openai":{"requests":50,"errors":5,"promptTokens":500}}}`); err != nil {
			t.Fatalf("upsert today: %v", err)
		}
		wantRequests += 50
		wantErrors += 5
	}

	handler := HandleUsageStats(repo)
	req := httptest.NewRequest(http.MethodGet, "/api/usage/stats?period=month", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body: %s)", rec.Code, rec.Body.String())
	}
	var resp UsageStatsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.TotalRequests != wantRequests {
		t.Errorf("expected %d total requests, got %d", wantRequests, resp.TotalRequests)
	}
	if resp.TotalErrors != wantErrors {
		t.Errorf("expected %d total errors, got %d", wantErrors, resp.TotalErrors)
	}
}
