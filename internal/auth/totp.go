package auth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	json "encoding/json/v2"

	"9router/proxy/internal/db"
)

const (
	// totpKvScope is the kv scope the config owns. A sibling scope's
	// prefix-scoped queries must not read it.
	totpKvScope = "totp"
	totpKvKey   = "config"
	// TotpStepSeconds and TotpDigits mirror Pro (and every authenticator
	// app's default): a 30 s step, 6 digits, one step of clock skew.
	TotpStepSeconds = 30
	TotpDigits      = 6
	// totpIssuer labels the entry in authenticator apps.
	totpIssuer = "9Router"
	// backupCodeCount mirrors Pro: 10 single-use codes shown once.
	backupCodeCount = 10
)

// TotpConfig is the persisted second-factor state. PendingSecret holds the
// two-step setup's unconfirmed secret: nothing is enforced until enable proves
// a valid code against it.
type TotpConfig struct {
	Enabled             bool     `json:"enabled"`
	Secret              string   `json:"secret"`
	BackupHashes        []string `json:"backupHashes"`
	PendingSecret       string   `json:"pendingSecret"`
	PendingBackupHashes []string `json:"pendingBackupHashes"`
	LastUsedStep        int64    `json:"lastUsedStep,omitempty"`
	CreatedAt           string   `json:"createdAt,omitempty"`
}

// totpMu covers every read-change-write of the config.
var totpMu sync.Mutex

// TotpLoadConfig reads the config. A missing row means off, the default. A row
// that cannot be read counts as on with no usable code: damaging it must not
// remove the second factor. `9router-go disable-totp` on the machine recovers.
func TotpLoadConfig(repo *db.Repo) TotpConfig {
	raw, err := repo.GetKV(totpKvScope, totpKvKey)
	if err != nil {
		return TotpConfig{Enabled: true}
	}
	if raw == "" {
		return TotpConfig{}
	}
	var cfg TotpConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return TotpConfig{Enabled: true}
	}
	return cfg
}

// TotpReset turns the second factor off without a code. Only the local command
// line calls it.
func TotpReset(repo *db.Repo) error {
	totpMu.Lock()
	defer totpMu.Unlock()
	return totpSaveConfig(repo, TotpConfig{})
}

func totpSaveConfig(repo *db.Repo, cfg TotpConfig) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return repo.SetKV(totpKvScope, totpKvKey, string(b))
}

// TotpEnabled reports whether a login needs a code.
func TotpEnabled(repo *db.Repo) bool {
	return TotpLoadConfig(repo).Enabled
}

var b32 = base32.NewEncoding("ABCDEFGHIJKLMNOPQRSTUVWXYZ234567").WithPadding(base32.NoPadding)

func totpDecodeSecret(secret string) ([]byte, error) {
	clean := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '=' || r == '-' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(secret)))
	if clean == "" {
		return nil, errors.New("empty totp secret")
	}
	return b32.DecodeString(clean)
}

// TotpCode renders the 6-digit RFC 6238 code for secret at time t.
func TotpCode(secret string, t time.Time) (string, error) {
	key, err := totpDecodeSecret(secret)
	if err != nil {
		return "", err
	}
	counter := uint64(t.Unix() / TotpStepSeconds)
	var msg [8]byte
	for i := 0; i < 8; i++ {
		msg[7-i] = byte(counter >> (8 * i))
	}
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[off]&0x7f) << 24) |
		(uint32(sum[off+1]) << 16) |
		(uint32(sum[off+2]) << 8) |
		uint32(sum[off+3])
	mod := uint32(1)
	for range TotpDigits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", TotpDigits, code%mod), nil
}

func verifyTotpStep(secret, code string, t time.Time) (int64, bool) {
	clean := strings.Join(strings.Fields(strings.TrimSpace(code)), "")
	if len(clean) != TotpDigits {
		return 0, false
	}
	for _, r := range clean {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	for delta := -1; delta <= 1; delta++ {
		step := t.Add(time.Duration(delta) * TotpStepSeconds * time.Second)
		if step.Unix() < 0 {
			continue
		}
		expected, err := TotpCode(secret, step)
		if err != nil {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(clean), []byte(expected)) == 1 {
			return step.Unix() / TotpStepSeconds, true
		}
	}
	return 0, false
}

// VerifyTotp accepts the current step plus one step each side (clock skew).
// The code must be exactly 6 digits; anything else fails closed.
func VerifyTotp(secret, code string, t time.Time) bool {
	_, ok := verifyTotpStep(secret, code, t)
	return ok
}

// GenerateTotpSecret returns a fresh 20-byte base32 secret (Pro parity).
func GenerateTotpSecret() (string, error) {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return b32.EncodeToString(buf), nil
}

const backupAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// GenerateBackupCodes returns count single-use codes shaped XXXX-XXXX. The
// alphabet is 32 characters, so byte%32 is uniform (no modulo bias).
func GenerateBackupCodes(count int) ([]string, error) {
	codes := make([]string, 0, count)
	for range count {
		buf := make([]byte, 8)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		raw := make([]byte, 8)
		for i, v := range buf {
			raw[i] = backupAlphabet[int(v)%len(backupAlphabet)]
		}
		codes = append(codes, string(raw[:4])+"-"+string(raw[4:]))
	}
	return codes, nil
}

func cleanBackupCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '-' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(code)))
}

// BackupCodeHash is how codes were stored before they were salted: whitespace
// and dashes stripped, uppercased, SHA-256 hex. Such codes are still accepted.
func BackupCodeHash(code string) string {
	sum := sha256.Sum256([]byte(cleanBackupCode(code)))
	return hex.EncodeToString(sum[:])
}

const (
	saltedCodePrefix  = "pbkdf2:"
	backupCodeRounds  = 200_000
	backupCodeSaltLen = 16
)

// saltedBackupHash renders pbkdf2:<salt>:<hash>. One setup shares one salt, so
// checking a code costs one derivation however many codes are left.
func saltedBackupHash(code, saltHex string) (string, error) {
	salt, err := hex.DecodeString(saltHex)
	if err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, cleanBackupCode(code), salt, backupCodeRounds, sha256.Size)
	if err != nil {
		return "", err
	}
	return saltedCodePrefix + saltHex + ":" + hex.EncodeToString(key), nil
}

// findBackupCode returns the index of the stored hash that code matches, or -1.
func findBackupCode(hashes []string, code string) int {
	bySalt := map[string]string{"": BackupCodeHash(code)}
	found := -1
	for i, stored := range hashes {
		salt := ""
		if rest, ok := strings.CutPrefix(stored, saltedCodePrefix); ok {
			salt, _, _ = strings.Cut(rest, ":")
		}
		want, known := bySalt[salt]
		if !known {
			var err error
			if want, err = saltedBackupHash(code, salt); err != nil {
				continue
			}
			bySalt[salt] = want
		}
		if subtle.ConstantTimeCompare([]byte(stored), []byte(want)) == 1 {
			found = i
		}
	}
	return found
}

// OtpauthURL renders the otpauth:// URI an authenticator app scans. SHA1, 6
// digits, 30 s — the parameters every app defaults to.
func OtpauthURL(secret, account string) string {
	if account == "" {
		account = totpIssuer
	}
	return "otpauth://totp/" + url.PathEscape(totpIssuer) + ":" + url.PathEscape(account) +
		"?secret=" + secret +
		"&issuer=" + url.QueryEscape(totpIssuer) +
		"&algorithm=SHA1&digits=6&period=30"
}

// TotpStartSetup is step 1 of setup: stores a PENDING secret + backup hashes.
// Nothing is enforced until step 2 proves a valid code.
func TotpStartSetup(repo *db.Repo) (secret, otpauth string, codes []string, err error) {
	totpMu.Lock()
	defer totpMu.Unlock()
	cfg := TotpLoadConfig(repo)
	if cfg.Enabled {
		return "", "", nil, errors.New("TOTP is already enabled")
	}
	secret, err = GenerateTotpSecret()
	if err != nil {
		return "", "", nil, err
	}
	codes, err = GenerateBackupCodes(backupCodeCount)
	if err != nil {
		return "", "", nil, err
	}
	salt := make([]byte, backupCodeSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", "", nil, err
	}
	hashes := make([]string, 0, len(codes))
	for _, c := range codes {
		hash, err := saltedBackupHash(c, hex.EncodeToString(salt))
		if err != nil {
			return "", "", nil, err
		}
		hashes = append(hashes, hash)
	}
	cfg.PendingSecret = secret
	cfg.PendingBackupHashes = hashes
	if err := totpSaveConfig(repo, cfg); err != nil {
		return "", "", nil, err
	}
	return secret, OtpauthURL(secret, totpIssuer), codes, nil
}

// TotpEnable is step 2: only a valid code against the pending secret activates
// TOTP.
func TotpEnable(repo *db.Repo, code string) bool {
	totpMu.Lock()
	defer totpMu.Unlock()
	cfg := TotpLoadConfig(repo)
	if cfg.PendingSecret == "" || !VerifyTotp(cfg.PendingSecret, code, time.Now()) {
		return false
	}
	cfg.Enabled = true
	cfg.Secret = cfg.PendingSecret
	cfg.BackupHashes = cfg.PendingBackupHashes
	cfg.PendingSecret = ""
	cfg.PendingBackupHashes = nil
	cfg.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	return totpSaveConfig(repo, cfg) == nil
}

// TotpDisable turns the second factor off, accepting either an authenticator
// code or a backup code.
func TotpDisable(repo *db.Repo, codeOrBackup string) bool {
	totpMu.Lock()
	defer totpMu.Unlock()
	cfg := TotpLoadConfig(repo)
	if !cfg.Enabled {
		return false
	}
	if !VerifyTotp(cfg.Secret, codeOrBackup, time.Now()) &&
		findBackupCode(cfg.BackupHashes, codeOrBackup) < 0 {
		return false
	}
	return totpSaveConfig(repo, TotpConfig{}) == nil
}

// TotpConsumeBackupCode verifies a backup code and removes its hash when it
// matches: single use, serialized under totpMu.
func TotpConsumeBackupCode(repo *db.Repo, code string) bool {
	totpMu.Lock()
	defer totpMu.Unlock()
	cfg := TotpLoadConfig(repo)
	if !cfg.Enabled {
		return false
	}
	i := findBackupCode(cfg.BackupHashes, code)
	if i < 0 {
		return false
	}
	cfg.BackupHashes = slices.Delete(cfg.BackupHashes, i, i+1)
	return totpSaveConfig(repo, cfg) == nil
}

// TotpVerifyLogin is the login-route check ported from Pro: a code containing a
// dash is a backup code (consumed on use), anything else must verify against
// the active secret and strictly advance LastUsedStep to prevent replay.
func TotpVerifyLogin(repo *db.Repo, code string) bool {
	code = strings.TrimSpace(code)
	if code == "" {
		return false
	}
	if strings.Contains(code, "-") {
		return TotpConsumeBackupCode(repo, code)
	}
	code = strings.ReplaceAll(code, " ", "")
	totpMu.Lock()
	defer totpMu.Unlock()
	cfg := TotpLoadConfig(repo)
	if !cfg.Enabled || cfg.Secret == "" {
		return false
	}
	step, ok := verifyTotpStep(cfg.Secret, code, time.Now())
	if !ok || step <= cfg.LastUsedStep {
		return false
	}
	cfg.LastUsedStep = step
	return totpSaveConfig(repo, cfg) == nil
}
