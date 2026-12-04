package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestApplyComboGroupsUpdateNormalizesAndDeduplicates(t *testing.T) {
	updates := map[string]any{
		"comboGroups": []any{
			map[string]any{
				"slug":        "Coding Stuff!",
				"name":        "  Coding  ",
				"description": "  IDE models ",
				"comboNames":  []any{"alpha", "beta", "alpha", ""},
			},
			map[string]any{
				"slug":       "coding-stuff",
				"name":       "Coding Second",
				"comboNames": []any{"beta", "gamma"},
			},
			map[string]any{
				"slug":       "all",
				"name":       "All",
				"comboNames": []any{"delta"},
			},
			map[string]any{
				"slug": "empty-name",
				"name": "   ",
			},
		},
		"comboUngroupedOrder": []any{" zed ", "yak", "zed", ""},
	}
	applyComboGroupsUpdate(updates)

	groups, ok := updates["comboGroups"].([]map[string]any)
	if !ok {
		t.Fatalf("comboGroups = %T, want []map[string]any", updates["comboGroups"])
	}
	if len(groups) != 3 {
		t.Fatalf("got %d groups, want 3 (blank name dropped): %+v", len(groups), groups)
	}
	if groups[0]["slug"] != "coding-stuff" || groups[0]["name"] != "Coding" {
		t.Errorf("group 0 = %+v", groups[0])
	}
	if groups[0]["description"] != "IDE models" {
		t.Errorf("group 0 description = %v, want IDE models", groups[0]["description"])
	}
	names0 := groups[0]["comboNames"].([]string)
	if len(names0) != 2 || names0[0] != "alpha" || names0[1] != "beta" {
		t.Errorf("group 0 comboNames = %v, want [alpha beta]", names0)
	}
	if groups[1]["slug"] != "coding-stuff-2" {
		t.Errorf("group 1 slug = %v, want coding-stuff-2", groups[1]["slug"])
	}
	// "beta" already belonged to group 0, so only "gamma" remains here.
	names1 := groups[1]["comboNames"].([]string)
	if len(names1) != 1 || names1[0] != "gamma" {
		t.Errorf("group 1 comboNames = %v, want [gamma]", names1)
	}
	// Reserved slug "all" must be rewritten.
	if groups[2]["slug"] != "group" {
		t.Errorf("reserved slug rewritten to %v, want group", groups[2]["slug"])
	}

	order, ok := updates["comboUngroupedOrder"].([]string)
	if !ok || len(order) != 2 || order[0] != "zed" || order[1] != "yak" {
		t.Errorf("comboUngroupedOrder = %v, want [zed yak]", updates["comboUngroupedOrder"])
	}
}

func TestSettingsEndpointPersistsComboGroups(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	router := setupTestRouter(repo)

	body := `{"comboGroups":[{"slug":"coding","name":"Coding","description":"IDE","comboNames":["c1","c2"]}],"comboUngroupedOrder":["u1"]}`
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings status = %d, body = %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/settings status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); !strings.Contains(got, `"comboGroups"`) || !strings.Contains(got, `"comboUngroupedOrder"`) {
		t.Errorf("GET body missing comboGroups keys: %s", got)
	}

	settings, err := repo.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if len(settings.ComboGroups) != 1 || settings.ComboGroups[0].Slug != "coding" || len(settings.ComboGroups[0].ComboNames) != 2 {
		t.Errorf("stored ComboGroups = %+v", settings.ComboGroups)
	}
	if len(settings.ComboUngroupedOrder) != 1 || settings.ComboUngroupedOrder[0] != "u1" {
		t.Errorf("stored ComboUngroupedOrder = %v", settings.ComboUngroupedOrder)
	}
}
