package auth

import (
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/vault"
)

func armTotp(t *testing.T, repo *db.Repo) (secret string, codes []string) {
	t.Helper()
	secret, _, codes, err := TotpStartSetup(repo)
	if err != nil {
		t.Fatal(err)
	}
	code, err := TotpCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !TotpEnable(repo, code) {
		t.Fatal("enable refused a valid code")
	}
	return secret, codes
}

// Damaging the stored second factor must not switch it off: whoever can break
// the row, or start the gateway without its key, would skip the code.
func TestUnreadableSecondFactorStaysRequired(t *testing.T) {
	for name, stored := range map[string]string{
		"garbage":            `{"enabled":tr`,
		"enabled, no secret": `{"enabled":true,"secret":""}`,
		"sealed, no key":     "",
	} {
		t.Run(name, func(t *testing.T) {
			repo := sessionTestRepo(t)
			if stored == "" {
				v, err := vault.New(make([]byte, vault.KeySize))
				if err != nil {
					t.Fatal(err)
				}
				repo.SetVault(v)
				armTotp(t, repo)
				repo.SetVault(vault.NewDisabled())
			} else if err := repo.SetKV(totpKvScope, totpKvKey, stored); err != nil {
				t.Fatal(err)
			}
			if !TotpEnabled(repo) {
				t.Error("login no longer asks for the code")
			}
			if TotpVerifyLogin(repo, "000000") || TotpVerifyLogin(repo, "AAAA-AAAA") {
				t.Error("an unreadable second factor accepted a code")
			}
			if _, _, _, err := TotpStartSetup(repo); err == nil {
				t.Error("setup replaced a second factor it could not read")
			}
			if err := TotpReset(repo); err != nil || TotpEnabled(repo) {
				t.Errorf("the local reset did not recover the login: %v", err)
			}
		})
	}
}

// A backup code is 40 bits. A plain SHA-256 of it falls to a dictionary run in
// seconds once the row leaks.
func TestBackupCodesAreSaltedAndOldOnesStillWork(t *testing.T) {
	repo := sessionTestRepo(t)
	_, codes := armTotp(t, repo)
	cfg := TotpLoadConfig(repo)
	for i, h := range cfg.BackupHashes {
		if h == BackupCodeHash(codes[i]) || strings.Contains(h, BackupCodeHash(codes[i])) {
			t.Fatal("a backup code is stored as a plain hash")
		}
	}
	if !TotpVerifyLogin(repo, strings.ToLower(codes[4])) || TotpVerifyLogin(repo, codes[4]) {
		t.Error("a backup code must work exactly once")
	}
	if left := len(TotpLoadConfig(repo).BackupHashes); left != 9 {
		t.Errorf("%d codes left, want 9", left)
	}

	cfg.BackupHashes = []string{BackupCodeHash("ABCD-EFGH")}
	if err := totpSaveConfig(repo, cfg); err != nil {
		t.Fatal(err)
	}
	if !TotpVerifyLogin(repo, "ABCD-EFGH") {
		t.Error("a code issued before the upgrade stopped working")
	}
}
