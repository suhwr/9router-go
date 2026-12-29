package dashboard

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/vault"
)

func TestPreventDuplicateAPIKeyPerProvider(t *testing.T) {
	t.Run("refuses duplicate API key on create with Vault enabled and never leaks key", func(t *testing.T) {
		repo, cleanup := setupTestDB(t)
		defer cleanup()
		v, err := vault.New(make([]byte, vault.KeySize))
		if err != nil {
			t.Fatal(err)
		}
		repo.SetVault(v)
		router := setupTestRouter(repo)

		secret := "sk-super-secret-duplicate-test-12345"
		first := postConnection(t, router, `{"provider":"openai","name":"Key 1","apiKey":"`+secret+`"}`)
		if first.Code != http.StatusOK {
			t.Fatalf("first create = %d: %s", first.Code, first.Body.String())
		}

		// Same key (even with surrounding whitespace) under a different name on same provider -> 409.
		second := postConnection(t, router, `{"provider":"openai","name":"Key 2","apiKey":"  `+secret+`  "}`)
		if second.Code != http.StatusConflict {
			t.Fatalf("duplicate create = %d, want 409: %s", second.Code, second.Body.String())
		}
		if strings.Contains(second.Body.String(), secret) {
			t.Fatalf("409 response leaked raw API key: %s", second.Body.String())
		}
		var conflict map[string]any
		if err := json.Unmarshal(second.Body.Bytes(), &conflict); err != nil {
			t.Fatalf("decode conflict: %v", err)
		}
		if conflict["code"] != "API_KEY_DUPLICATE" {
			t.Errorf("code = %v, want API_KEY_DUPLICATE", conflict["code"])
		}
		if conflict["existingName"] != "Key 1" {
			t.Errorf("existingName = %v, want Key 1", conflict["existingName"])
		}

		// Same key on a DIFFERENT provider MUST still be allowed (strict provider isolation).
		otherProv := postConnection(t, router, `{"provider":"deepseek","name":"DeepSeek 1","apiKey":"`+secret+`"}`)
		if otherProv.Code != http.StatusOK {
			t.Fatalf("same key on another provider = %d, want 200: %s", otherProv.Code, otherProv.Body.String())
		}
	})

	t.Run("detects duplicate across canonical provider aliases", func(t *testing.T) {
		repo, cleanup := setupTestDB(t)
		defer cleanup()
		router := setupTestRouter(repo)

		if rec := postConnection(t, router, `{"provider":"opencode","name":"OC 1","apiKey":"oc-key-999"}`); rec.Code != http.StatusOK {
			t.Fatalf("first create = %d: %s", rec.Code, rec.Body.String())
		}
		dup := postConnection(t, router, `{"provider":"oc","name":"OC 2","apiKey":"oc-key-999"}`)
		if dup.Code != http.StatusConflict {
			t.Fatalf("alias duplicate = %d, want 409: %s", dup.Code, dup.Body.String())
		}
	})

	t.Run("refuses duplicate API key on update and allowOverwrite, allows editing own metadata", func(t *testing.T) {
		repo, cleanup := setupTestDB(t)
		defer cleanup()
		router := setupTestRouter(repo)

		r1 := postConnection(t, router, `{"provider":"openai","name":"Key 1","apiKey":"sk-key-one"}`)
		r2 := postConnection(t, router, `{"provider":"openai","name":"Key 2","apiKey":"sk-key-two"}`)
		if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
			t.Fatalf("creates failed: %d / %d", r1.Code, r2.Code)
		}
		var c1, c2 map[string]any
		_ = json.Unmarshal(r1.Body.Bytes(), &c1)
		_ = json.Unmarshal(r2.Body.Bytes(), &c2)
		id1, _ := c1["id"].(string)
		id2, _ := c2["id"].(string)

		// Updating Key 2 to use Key 1's API key -> 409.
		req := httptest.NewRequest(http.MethodPut, "/api/connections/"+id2, strings.NewReader(`{"apiKey":"sk-key-one"}`))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("duplicate update = %d, want 409: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "sk-key-one") {
			t.Fatalf("update 409 leaked raw API key: %s", rec.Body.String())
		}

		// allowOverwrite on Key 2's name with Key 1's API key -> 409.
		ow := postConnection(t, router, `{"provider":"openai","name":"Key 2","apiKey":"sk-key-one","allowOverwrite":true}`)
		if ow.Code != http.StatusConflict {
			t.Fatalf("allowOverwrite colliding key = %d, want 409: %s", ow.Code, ow.Body.String())
		}

		// Editing Key 1's own name while keeping its own API key -> 200.
		selfEdit := httptest.NewRequest(http.MethodPut, "/api/connections/"+id1, strings.NewReader(`{"name":"Key 1 Renamed","apiKey":"sk-key-one"}`))
		selfRec := httptest.NewRecorder()
		router.ServeHTTP(selfRec, selfEdit)
		if selfRec.Code != http.StatusOK {
			t.Fatalf("self edit = %d, want 200: %s", selfRec.Code, selfRec.Body.String())
		}
	})

	t.Run("un-confirmed session cannot use 409 duplicate as a key-existence oracle", func(t *testing.T) {
		f := newStepUpFixture(t)
		if err := f.repo.CreateProviderConnectionFull(t.Context(), "oa1", "openai", "apikey", "OA One", nil,
			`{"apiKey":"real-openai-key"}`); err != nil {
			t.Fatal(err)
		}
		// Creating a second connection with the same key WITHOUT step-up must answer 403 step_up_required, NOT 409.
		recCreate := f.send(http.MethodPost, "/api/connections", `{"provider":"openai","name":"Probe","apiKey":"real-openai-key"}`)
		if !stepUpRequired(recCreate) {
			t.Fatalf("un-confirmed create with existing key = %d %s, want 403 step_up_required (no existence oracle)", recCreate.Code, recCreate.Body.String())
		}

		// Updating another connection to oa1's key without step-up must also answer 403, NOT 409.
		if err := f.repo.CreateProviderConnectionFull(t.Context(), "oa2", "openai", "apikey", "OA Two", nil,
			`{"apiKey":"other-openai-key"}`); err != nil {
			t.Fatal(err)
		}
		recUpdate := f.send(http.MethodPut, "/api/connections/oa2", `{"apiKey":"real-openai-key"}`)
		if !stepUpRequired(recUpdate) {
			t.Fatalf("un-confirmed update with existing key = %d %s, want 403 step_up_required (no existence oracle)", recUpdate.Code, recUpdate.Body.String())
		}
	})
}
