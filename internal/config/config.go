package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/spf13/viper"

	"9router/proxy/internal/atomicfile"
	"9router/proxy/internal/constants"
	"9router/proxy/internal/log"
	"9router/proxy/internal/secretpolicy"
)

// Config holds the proxy gateway configuration.
type Config struct {
	Host                string
	Port                int
	DataDir             string
	DatabasePath        string
	JWTSecret           string
	InitialPassword     string
	RTKEnabled          bool
	CavemanEnabled      bool
	PonytailEnabled     bool
	ADHDEnabled         bool
	SeatAttemptBudgetMs int
}

// NewViper creates and configures a new Viper instance reading from .env with standard defaults.
func NewViper() *viper.Viper {
	return NewViperWithFile(".env")
}

// NewViperWithFile creates and configures a new Viper instance with the specified env file path.
func NewViperWithFile(configFile string) *viper.Viper {
	v := viper.New()
	if configFile != "" {
		v.SetConfigFile(configFile)
		v.SetConfigType("env")
	}

	v.AutomaticEnv()

	v.SetDefault("PORT", 20130)
	v.SetDefault("RTK_ENABLED", true)
	v.SetDefault("CAVEMAN_ENABLED", false)
	v.SetDefault("PONYTAIL_ENABLED", false)
	v.SetDefault("ADHD_ENABLED", false)
	v.SetDefault("SEAT_ATTEMPT_BUDGET_MS", 0)

	if configFile != "" {
		if err := v.ReadInConfig(); err != nil {
			var configFileNotFoundError viper.ConfigFileNotFoundError
			if !errors.Is(err, os.ErrNotExist) && !os.IsNotExist(err) && !errors.As(err, &configFileNotFoundError) {
				log.Warn("config", "read config file failed", "file", configFile, "error", err)
			}
		}
		syncEnvFromViper(v)
	}

	return v
}

func syncEnvFromViper(v *viper.Viper) {
	if v == nil {
		return
	}
	proxyKeys := []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
		"NO_PROXY", "no_proxy",
		"STRICT_SSL",
		"FORCE_FALLBACK_ON_ALL_UNAVAILABLE",
		"MAX_JSON_BODY_SIZE_MB",
		"FETCH_CONNECT_TIMEOUT_MS",
		"MINIMAX_CODE_RESPONSE_HEADERS_TIMEOUT_MS",
	}
	for _, key := range proxyKeys {
		if os.Getenv(key) == "" {
			if val := strings.TrimSpace(v.GetString(key)); val != "" {
				_ = os.Setenv(key, val)
			}
		}
	}
	allProxy := os.Getenv("ALL_PROXY")
	if allProxy == "" {
		allProxy = os.Getenv("all_proxy")
	}
	if allProxy != "" {
		if os.Getenv("HTTP_PROXY") == "" && os.Getenv("http_proxy") == "" {
			_ = os.Setenv("HTTP_PROXY", allProxy)
		}
		if os.Getenv("HTTPS_PROXY") == "" && os.Getenv("https_proxy") == "" {
			_ = os.Setenv("HTTPS_PROXY", allProxy)
		}
	}
}

// ProvideViper returns a configured Viper instance for dependency injection.
func ProvideViper() *viper.Viper {
	return NewViper()
}

// ProvideConfig provides *Config for dependency injection using the provided Viper instance.
func ProvideConfig(v *viper.Viper) *Config {
	return LoadConfigFromViper(v)
}

// ResolveDataDir returns the base data directory: DATA_DIR env, else the
// value from .env, else the platform default (~/.9router, or
// %APPDATA%/9router on Windows).
//
// The .env read is load-bearing, not a convenience. The server resolves its
// data dir through viper (LoadConfigFromViper), which does read .env, while
// `9router-go status|stop|logs` runs in a separate short-lived process that
// never boots the server. Reading only os.Getenv here meant a deployment
// configured purely through .env — every Docker/compose setup — had the CLI
// look at a different directory than the running daemon: status reported "not
// running" against a live listener, stop refused to kill it, and logs claimed
// no log existed. Both sides now answer the same question the same way.
func ResolveDataDir() string {
	if dataDir := strings.TrimSpace(os.Getenv("DATA_DIR")); dataDir != "" {
		return dataDir
	}
	if dataDir := dataDirFromEnvFile(); dataDir != "" {
		return dataDir
	}
	if homeDir, err := os.UserHomeDir(); err == nil {
		if runtime.GOOS == "windows" {
			appData := os.Getenv("APPDATA")
			if appData == "" {
				appData = filepath.Join(homeDir, "AppData", "Roaming")
			}
			return filepath.Join(appData, "9router")
		}
		return filepath.Join(homeDir, ".9router")
	}
	return ".9router"
}

func dataDirFromEnvFile() string {
	for _, path := range envFileCandidates() {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		v := viper.New()
		v.SetConfigFile(path)
		v.SetConfigType("env")
		if err := v.ReadInConfig(); err != nil {
			continue
		}
		if dir := strings.TrimSpace(v.GetString("DATA_DIR")); dir != "" {
			return dir
		}
	}
	return ""
}

func envFileCandidates() []string {
	candidates := []string{".env"}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), ".env"))
	}
	return candidates
}

// LoadConfig loads the configuration from environment variables, .env file, and platform defaults using Viper.
func LoadConfig() *Config {
	return LoadConfigFromViper(NewViper())
}

// LoadConfigFromViper builds *Config using the given Viper instance.
func LoadConfigFromViper(v *viper.Viper) *Config {
	if v == nil {
		v = NewViper()
	}
	host := strings.TrimSpace(v.GetString("HOST"))
	if host == "" {
		host = strings.TrimSpace(v.GetString("BIND_ADDR"))
	}
	if host == "" {
		host = "127.0.0.1"
	}

	port := v.GetInt("PORT")
	if port <= 0 {
		port = 20130 // Default port (unified port)
	}

	dataDir := v.GetString("DATA_DIR")
	if dataDir == "" {
		dataDir = ResolveDataDir()
	}

	// Ensure the base data directory exists
	if err := os.MkdirAll(dataDir, constants.FilePermDir); err != nil {
		log.Warn("config", "create data dir failed", "dir", dataDir, "error", err)
	}
	if v.GetString("DATA_DIR") == "" {
		// Older versions created it readable by every account. A directory the
		// operator chose may serve other purposes, so its mode is left alone.
		_ = os.Chmod(dataDir, constants.FilePermDir)
	}

	// DATABASE_URL selects the engine via its DSN prefix (postgres:// →
	// PostgreSQL, anything else → SQLite; see db.detectEngine). It takes
	// precedence over DB_PATH so deployments switch engines with one variable.
	dbPath := strings.TrimSpace(v.GetString("DATABASE_URL"))
	if dbPath == "" {
		// Database file: DB_PATH overrides default DATA_DIR/db/data.sqlite
		dbPath = v.GetString("DB_PATH")
	}
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "db", "data.sqlite")
	} else if fi, err := os.Stat(dbPath); err == nil && fi.IsDir() {
		if _, err := os.Stat(filepath.Join(dbPath, "db", "data.sqlite")); err == nil {
			dbPath = filepath.Join(dbPath, "db", "data.sqlite")
		} else if _, err := os.Stat(filepath.Join(dbPath, "data.sqlite")); err == nil {
			dbPath = filepath.Join(dbPath, "data.sqlite")
		} else if _, err := os.Stat(filepath.Join(dbPath, "9router.db")); err == nil {
			dbPath = filepath.Join(dbPath, "9router.db")
		} else {
			dbPath = filepath.Join(dbPath, "db", "data.sqlite")
		}
	}

	// INITIAL_PASSWORD has no hardcoded default — an empty value forces the
	// operator to set one explicitly rather than shipping a known password.
	initialPassword := v.GetString("INITIAL_PASSWORD")
	if initialPassword != "" {
		if err := secretpolicy.CheckPassword(initialPassword); err != nil {
			warnOnce("INITIAL_PASSWORD ignored; set a stronger one, use first-run setup on this machine, or run `9router-go reset-password`",
				"INITIAL_PASSWORD", err)
			initialPassword = ""
		}
	}

	rtkEnabled := v.GetBool("RTK_ENABLED")
	cavemanEnabled := v.GetBool("CAVEMAN_ENABLED")
	ponytailEnabled := v.GetBool("PONYTAIL_ENABLED")
	adhdEnabled := v.GetBool("ADHD_ENABLED")
	seatAttemptBudgetMs := v.GetInt("SEAT_ATTEMPT_BUDGET_MS")

	return &Config{
		Host:                host,
		Port:                port,
		DataDir:             dataDir,
		DatabasePath:        dbPath,
		JWTSecret:           loadJWTSecret(v, dataDir),
		InitialPassword:     initialPassword,
		RTKEnabled:          rtkEnabled,
		CavemanEnabled:      cavemanEnabled,
		PonytailEnabled:     ponytailEnabled,
		ADHDEnabled:         adhdEnabled,
		SeatAttemptBudgetMs: seatAttemptBudgetMs,
	}
}

var warnedSettings sync.Map

// warnOnce reports a refused setting a single time: the configuration is
// reloaded on many requests, and the warning would flood the log.
func warnOnce(message, setting string, err error) {
	if _, seen := warnedSettings.LoadOrStore(setting, true); !seen {
		log.Warn("config", message, "reason", err)
	}
}

// externalJWTSecret returns the operator's JWT_SECRET when it is strong enough
// to sign sessions.
func externalJWTSecret(v *viper.Viper) (string, bool) {
	var secret string
	if v != nil {
		secret = v.GetString("JWT_SECRET")
	}
	if secret == "" {
		secret = os.Getenv("JWT_SECRET")
	}
	if secret == "" {
		return "", false
	}
	if err := secretpolicy.CheckSigningSecret(secret); err != nil {
		warnOnce("JWT_SECRET ignored; using the generated secret in DATA_DIR instead", "JWT_SECRET", err)
		return "", false
	}
	return secret, true
}

func loadJWTSecret(v *viper.Viper, dataDir string) string {
	if secret, ok := externalJWTSecret(v); ok {
		return secret
	}
	if data, err := atomicfile.ReadPrivate(filepath.Join(dataDir, jwtSecretFilename)); err == nil {
		// A truncated or hand-edited file is replaced like a weak JWT_SECRET.
		if stored := strings.TrimSpace(string(data)); secretpolicy.CheckSigningSecret(stored) == nil {
			return stored
		}
	}
	generated, err := writeNewJWTSecret(dataDir)
	if err != nil {
		log.Warn("config", "write JWT secret failed", "dir", dataDir, "error", err)
	}
	return generated
}

const jwtSecretFilename = "jwt-secret"

// writeNewJWTSecret replaces the stored signing secret. The secret is returned
// even when it could not be persisted, so this process can keep serving; it is
// empty only when the system has no randomness, never a static fallback.
func writeNewJWTSecret(dataDir string) (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(random)
	return secret, atomicfile.WriteFile(filepath.Join(dataDir, jwtSecretFilename), []byte(secret), constants.FilePermKey)
}

// RotateJWTSecret replaces the generated signing secret, which ends every
// session. It reports false when the secret in use comes from JWT_SECRET: only
// the operator can change that one.
func RotateJWTSecret() (bool, error) {
	v := NewViper()
	if _, external := externalJWTSecret(v); external {
		return false, nil
	}
	if _, err := writeNewJWTSecret(LoadConfigFromViper(v).DataDir); err != nil {
		return false, err
	}
	return true, nil
}
