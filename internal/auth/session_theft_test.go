package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"9router/proxy/internal/db"
)

func sessionTestRepo(t *testing.T) *db.Repo {
	t.Helper()
	database, err := db.OpenDatabase(filepath.Join(t.TempDir(), "session.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.EnsureCoreSchema(database); err != nil {
		t.Fatal(err)
	}
	return db.NewRepo(database)
}

func sessionTestEnv(t *testing.T) (dataDir string) {
	t.Helper()
	dataDir = t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("JWT_SECRET", "")
	epochReset(t)
	return dataDir
}

func storeHash(t *testing.T, repo *db.Repo, hash string, version int) {
	t.Helper()
	if err := repo.UpdateSettingsRaw(map[string]any{"password": hash, "tokenVersion": version}); err != nil {
		t.Fatal(err)
	}
}

// Whoever copied the signing secret can write any claim. The version is a small
// number, so a token that leaves the fingerprint out must not be accepted.
func TestVerifyRejectsATokenWithoutThePasswordFingerprint(t *testing.T) {
	sessionTestEnv(t)
	SetSessionEpoch(3, "")
	forged, err := Sign(Secret(), time.Now(), TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	SetSessionEpoch(3, PasswordFingerprint("stored-hash"))
	if Verify(forged, Secret()) {
		t.Fatal("a token without the password fingerprint was accepted")
	}
}

func TestRotateLocalSecretsEndsEveryCredentialMadeFromThem(t *testing.T) {
	sessionTestEnv(t)
	oldSecret, oldCLI := Secret(), CLIToken()
	session, err := Sign(oldSecret, time.Now(), TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	if rotated, err := RotateLocalSecrets(); err != nil || !rotated {
		t.Fatalf("RotateLocalSecrets = %v, %v; want true, nil", rotated, err)
	}
	if Secret() == oldSecret || len(Secret()) < 32 {
		t.Error("the signing secret was not replaced")
	}
	if Verify(session, Secret()) {
		t.Error("a session from before the rotation still verifies")
	}
	if ValidCLIToken(oldCLI) {
		t.Error("the CLI token from before the rotation still works")
	}
	if !ValidCLIToken(CLIToken()) {
		t.Error("the new CLI token does not work")
	}
}

func TestRotateLocalSecretsReportsAnExternalSigningSecret(t *testing.T) {
	sessionTestEnv(t)
	t.Setenv("JWT_SECRET", "external-signing-secret-0123456789abcdef")
	if rotated, err := RotateLocalSecrets(); err != nil || rotated {
		t.Fatalf("RotateLocalSecrets = %v, %v; want false, nil because JWT_SECRET is not ours to change", rotated, err)
	}
}

// `9router-go reset-password` runs as another process while the gateway serves.
func TestRunningGatewayNoticesAnExternalReset(t *testing.T) {
	sessionTestEnv(t)
	t.Setenv("JWT_SECRET", "external-signing-secret-0123456789abcdef")
	repo := sessionTestRepo(t)
	storeHash(t, repo, "hash-one", 1)
	LoadSessionEpoch(repo)
	session, err := Sign(Secret(), time.Now(), TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	if !Verify(session, Secret()) {
		t.Fatal("the session must work before the reset")
	}
	storeHash(t, repo, "hash-two", 2)
	expireSessionStateForTest()
	if Verify(session, Secret()) {
		t.Fatal("a session from before the reset still works without a restart")
	}
}

func TestLogoutSurvivesARestart(t *testing.T) {
	for name, ttl := range map[string]time.Duration{"24h": TokenTTL, "never": 0} {
		t.Run(name, func(t *testing.T) {
			sessionTestEnv(t)
			repo := sessionTestRepo(t)
			storeHash(t, repo, "hash-one", 1)
			LoadSessionEpoch(repo)
			session, err := Sign(Secret(), time.Now(), ttl)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
			req.AddCookie(&http.Cookie{Name: CookieName, Value: session})
			RevokeRequestSession(req)

			forgetRevokedTokensForTest() // what a restart does
			LoadSessionEpoch(repo)
			if Verify(session, Secret()) {
				t.Fatal("a logged-out session works again after a restart")
			}
			raw, _ := repo.GetKVScope(revokedSessionsScope)
			for key := range raw {
				if key == session {
					t.Fatal("the token itself was stored instead of its digest")
				}
			}
		})
	}
}

func TestSecretFilesAreOwnerOnly(t *testing.T) {
	dir := sessionTestEnv(t)
	_, _ = Secret(), CLIToken()
	if _, err := RotateLocalSecrets(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"jwt-secret", filepath.Join("auth", "cli-secret")} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s mode = %o, want 600", name, perm)
		}
	}
}

func expireSessionStateForTest() {
	sessionState.mu.Lock()
	sessionState.readAt = time.Time{}
	sessionState.mu.Unlock()
}

func forgetRevokedTokensForTest() {
	revokedTokensMu.Lock()
	clear(revokedTokens)
	revokedTokensMu.Unlock()
}
