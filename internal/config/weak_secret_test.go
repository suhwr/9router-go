package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const strongJWTSecret = "4f1c9a7be2d85360c1f7ab94e6d20835"

func loadWithSecrets(t *testing.T, jwt, password string) *Config {
	t.Helper()
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("JWT_SECRET", jwt)
	t.Setenv("INITIAL_PASSWORD", password)
	return LoadConfig()
}

// A signing secret anyone can guess lets anyone mint an admin session, so a
// guessable JWT_SECRET must never become the signing key.
func TestLoadConfig_GuessableJWTSecretIsReplaced(t *testing.T) {
	for name, secret := range map[string]string{
		"value shipped in .env.example": "change-me-to-a-long-random-secret",
		"other placeholder":             "CHANGEME_CHANGEME_CHANGEME_CHANGEME",
		"too short":                     "s3cr3t",
		"one repeated character":        strings.Repeat("a", 64),
	} {
		t.Run(name, func(t *testing.T) {
			cfg := loadWithSecrets(t, secret, "")
			if cfg.JWTSecret == secret {
				t.Fatalf("guessable JWT_SECRET was used as the signing key")
			}
			if len(cfg.JWTSecret) < 32 {
				t.Fatalf("replacement secret has %d characters, want at least 32", len(cfg.JWTSecret))
			}
			if again := LoadConfig().JWTSecret; again != cfg.JWTSecret {
				t.Fatal("replacement secret changed between loads; every session would end at once")
			}
		})
	}
}

func TestLoadConfig_StrongJWTSecretIsKept(t *testing.T) {
	if cfg := loadWithSecrets(t, strongJWTSecret, ""); cfg.JWTSecret != strongJWTSecret {
		t.Fatalf("a strong JWT_SECRET must be used as given")
	}
}

func TestLoadConfig_GuessableInitialPasswordIsIgnored(t *testing.T) {
	for _, password := range []string{
		"change-me", "123456", "123456789012", "password", "Password1234!",
		"admin", "9router", "aaaaaaaaaaaaaaaa", "short1!",
	} {
		t.Run(password, func(t *testing.T) {
			if cfg := loadWithSecrets(t, strongJWTSecret, password); cfg.InitialPassword != "" {
				t.Fatalf("guessable INITIAL_PASSWORD %q was accepted", password)
			}
		})
	}
}

func TestLoadConfig_StrongInitialPasswordIsKept(t *testing.T) {
	const password = "kopi-hitam-tanpa-gula-71"
	if cfg := loadWithSecrets(t, strongJWTSecret, password); cfg.InitialPassword != password {
		t.Fatalf("InitialPassword = %q, want the configured value", cfg.InitialPassword)
	}
}

// Copying the example unchanged is the most common first install.
func TestEnvExampleShipsNoSecretValues(t *testing.T) {
	f, err := os.Open(filepath.Join("..", "..", ".env.example"))
	if err != nil {
		t.Fatalf("open .env.example: %v", err)
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#") {
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "JWT_SECRET", "INITIAL_PASSWORD", "ROUTER_MASTER_KEY", "ALLOW_PRIVATE_NETWORKING":
			if strings.TrimSpace(value) != "" {
				t.Errorf(".env.example sets %s; it must ship empty or commented out", key)
			}
		}
	}
}
