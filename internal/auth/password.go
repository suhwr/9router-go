package auth

import (
	"strings"

	"golang.org/x/crypto/bcrypt"

	"9router/proxy/internal/keikey"
)

// HashPassword returns the Argon2id verifier stored for the dashboard password.
func HashPassword(password string) (string, error) { return keikey.Hash(password) }

// VerifyPassword checks a password against a stored verifier. Installs that
// predate Argon2id hold a bcrypt hash, which keeps working until the next
// successful login replaces it.
func VerifyPassword(password, stored string) bool {
	if password == "" || stored == "" {
		return false
	}
	if strings.HasPrefix(stored, "$argon2id$") {
		return keikey.Verify(password, stored)
	}
	return bcrypt.CompareHashAndPassword([]byte(stored), []byte(password)) == nil
}

// PasswordNeedsRehash reports whether a stored verifier predates Argon2id.
func PasswordNeedsRehash(stored string) bool {
	return stored != "" && !strings.HasPrefix(stored, "$argon2id$")
}
