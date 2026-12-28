package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"path/filepath"
	"strings"

	"9router/proxy/internal/atomicfile"
	"9router/proxy/internal/config"
	"9router/proxy/internal/constants"
)

// cliAuthSalt mirrors upstream's CLI_TOKEN_SALT ("9r-cli-auth") in
// src/shared/utils/machineId.js: the dashboard CLI token is
// sha256(rawMachineID + salt + cliSecret).hex[:16].
const cliAuthSalt = "9r-cli-auth"

// CLIToken returns the local CLI token, deriving it exactly like upstream
// Next (machine-id + cli-secret files under DATA_DIR) so the Go server
// accepts the same x-9r-cli-token the CLI and the Next dashboard use.
func CLIToken() string {
	dir := config.ResolveDataDir()
	raw := readOrCreateHexFile(filepath.Join(dir, "machine-id"), 16)
	secret := readOrCreateHexFile(cliSecretPath(), cliSecretBytes)
	sum := sha256.Sum256([]byte(raw + cliAuthSalt + secret))
	return hex.EncodeToString(sum[:])[:16]
}

// ValidCLIToken reports whether the presented CLI token matches this
// machine's derived token. Upstream compares against the derived value;
// presence alone must never authenticate, otherwise any remote caller could
// set an arbitrary header value and bypass the login gate.
func ValidCLIToken(provided string) bool {
	if provided == "" {
		return false
	}
	expected := CLIToken()
	if len(provided) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

// readOrCreateHexFile loads a hex secret file, generating and persisting
// (0600) n random bytes on first use, mirroring upstream's loadRawMachineId
// / loadCliSecret persistence.
const cliSecretBytes = 32

func cliSecretPath() string { return filepath.Join(config.ResolveDataDir(), "auth", "cli-secret") }

// RotateLocalSecrets replaces the secrets behind session cookies and the local
// CLI token. A password reset is what an operator does after a break-in, and a
// copied secret would keep opening the dashboard whatever the password is.
// sessionsRotated is false when JWT_SECRET is set outside DATA_DIR.
func RotateLocalSecrets() (sessionsRotated bool, err error) {
	buf := make([]byte, cliSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return false, err
	}
	if err := atomicfile.WriteFile(cliSecretPath(), []byte(hex.EncodeToString(buf)), constants.FilePermKey); err != nil {
		return false, err
	}
	return config.RotateJWTSecret()
}

func readOrCreateHexFile(path string, n int) string {
	if data, err := atomicfile.ReadPrivate(path); err == nil {
		if v := strings.TrimSpace(string(data)); v != "" {
			return v
		}
	}
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	v := hex.EncodeToString(buf)
	// Temp → sync → rename: a half-written machine-id or cli-secret would make
	// every later CLI token derive from different bytes.
	if err := atomicfile.WriteFile(path, []byte(v), constants.FilePermKey); err != nil {
		return v
	}
	return v
}
