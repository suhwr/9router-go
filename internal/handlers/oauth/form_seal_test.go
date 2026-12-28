package oauth

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"9router/proxy/internal/db"
	"9router/proxy/internal/vault"
)

func sealingOAuthHandler(t *testing.T) *OAuthHandler {
	t.Helper()
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	repo := db.NewRepo(nil)
	repo.SetVault(v)
	return NewOAuthHandler(repo)
}

func openedField(t *testing.T, h *OAuthHandler, answer map[string]any, name string) string {
	t.Helper()
	sealed, _ := answer[name].(string)
	if !vault.IsSealedText(sealed) {
		t.Fatalf("%s is readable in the answer", name)
	}
	plain, err := h.Repo.Vault().OpenText(vault.FormHandoffPurpose, sealed)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

func TestKiroAutoImportNeverAnswersAReadableToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cache := filepath.Join(home, ".aws", "sso", "cache")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "kiro-auth-token.json"), []byte(`{"refreshToken":"aorAAAAAG-kiro-refresh","region":"us-east-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	h := sealingOAuthHandler(t)
	rec := httptest.NewRecorder()
	h.HandleKiroAutoImport(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	var answer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if got := openedField(t, h, answer, "refreshToken"); got != "aorAAAAAG-kiro-refresh" {
		t.Errorf("refreshToken = %q", got)
	}

	rec = httptest.NewRecorder()
	NewOAuthHandler(nil).HandleKiroAutoImport(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "kiro-refresh") {
		t.Errorf("without a master key: %d %s", rec.Code, rec.Body.String())
	}
}

func TestKiroImportRefusesATokenSealedElsewhere(t *testing.T) {
	h := sealingOAuthHandler(t)
	sealed, err := h.Repo.Vault().SealText("another-purpose", "a-token")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.HandleKiroImport(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"refreshToken":"`+sealed+`"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}
