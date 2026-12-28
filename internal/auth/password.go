package auth

import (
	"strings"

	"golang.org/x/crypto/bcrypt"

	"9router/proxy/internal/keikey"
)

// kdfSlots bounds how many password hashes run at once. Argon2id takes 64 MiB
// per run, so without a bound a burst of logins exhausts the machine's memory.
var kdfSlots = make(chan struct{}, 3)

// HashPassword returns the Argon2id verifier stored for the dashboard password.
func HashPassword(password string) (string, error) {
	kdfSlots <- struct{}{}
	defer func() { <-kdfSlots }()
	return keikey.Hash(password)
}

// VerifyPassword checks a password against a stored verifier. Installs that
// predate Argon2id hold a bcrypt hash, which keeps working until the next
// successful login replaces it.
func VerifyPassword(password, stored string) bool {
	if password == "" || stored == "" {
		return false
	}
	kdfSlots <- struct{}{}
	defer func() { <-kdfSlots }()
	if strings.HasPrefix(stored, "$argon2id$") {
		return keikey.Verify(password, stored)
	}
	return bcrypt.CompareHashAndPassword([]byte(stored), []byte(password)) == nil
}

// PasswordNeedsRehash reports whether a stored verifier predates Argon2id.
func PasswordNeedsRehash(stored string) bool {
	return stored != "" && !strings.HasPrefix(stored, "$argon2id$")
}
