package auth

import (
	"testing"
	"time"
)

// TestSessionRejectsTokenForgedFromSealedPasswordCiphertext documents and pins
// why a copy of data.sqlite alone (containing a 9rv1: sealed settings.password)
// cannot forge a valid dashboard session JWT even if jwt-secret were known:
// PasswordFingerprint is derived from the unsealed verifier hash in memory, not
// the sealed ciphertext string stored on disk.
func TestSessionRejectsTokenForgedFromSealedPasswordCiphertext(t *testing.T) {
	secret := "test-jwt-secret-0123456789abcdef0123456789abcdef"
	unsealedVerifier := "$argon2id$v=19$m=65536,t=3,p=4$salt$verifier"
	sealedOnDisk := "9rv1:AAAAAAAAAAAAAAAAAAAAAA==:ciphertext-from-sqlite"

	// Server loads epoch using the unsealed password hash (via vault).
	SetSessionEpoch(1, PasswordFingerprint(unsealedVerifier))
	t.Cleanup(func() { SetSessionEpoch(0, "") })

	// Legitimate session minted while epoch holds the unsealed fingerprint verifies.
	validTok, err := Sign(secret, time.Now(), time.Hour)
	if err != nil {
		t.Fatalf("Sign valid: %v", err)
	}
	if !Verify(validTok, secret) {
		t.Fatal("valid session token rejected")
	}

	// An attacker holding only the raw SQLite ciphertext computes ph from the
	// sealed blob; that forged token must be rejected by the running server.
	SetSessionEpoch(1, PasswordFingerprint(sealedOnDisk))
	forgedTok, err := Sign(secret, time.Now(), time.Hour)
	if err != nil {
		t.Fatalf("Sign forged: %v", err)
	}
	// Restore server's true unsealed epoch and verify rejection.
	SetSessionEpoch(1, PasswordFingerprint(unsealedVerifier))
	if Verify(forgedTok, secret) {
		t.Fatal("token forged from sealed settings.password ciphertext was accepted")
	}
}
