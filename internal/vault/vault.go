package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"9router/proxy/internal/atomicfile"
	"9router/proxy/internal/constants"
	"9router/proxy/internal/log"
)

// ZeroBytes overwrites b with zeros and pins liveness past the clear so
// ephemeral cryptographic key material (DEKs, copied KEKs, plaintext buffers)
// does not linger in heap memory after return.
func ZeroBytes(b []byte) {
	if len(b) == 0 {
		return
	}
	clear(b)
	runtime.KeepAlive(b)
}

// MasterKeyEnv names the base64 32-byte key-encryption key.
// PreviousMasterKeyEnv holds the retired key so a rotation stays reversible.
// MasterKeyFilename is the per-install key file created inside DATA_DIR when
// ROUTER_MASTER_KEY is unset so new installs do not store credentials in clear.
const (
	MasterKeyEnv         = "ROUTER_MASTER_KEY"
	PreviousMasterKeyEnv = "ROUTER_MASTER_KEY_PREVIOUS"
	MasterKeyFilename    = "master.key"
)

// KeySize is the required master-key and DEK length: AES-256.
const KeySize = 32

// Errors callers branch on. Everything else is wrapped with an op prefix.
var (
	// ErrDisabled is returned by Seal when no master key is configured. The
	// install then keeps writing plaintext rather than refusing to boot.
	ErrDisabled = errors.New("vault: no master key configured")
	// ErrTampered is returned by Open when GCM authentication fails: a
	// tampered ciphertext, a DEK wrapped under a different master key, or a
	// wrong master key.
	ErrTampered = errors.New("vault: authentication failed")
	// ErrKeyMissing is returned by Load when sealed data exists but its key is
	// gone.
	ErrKeyMissing = errors.New("vault: the master key for the stored credentials is missing")
	// errNoMasterKey separates "not configured" (normal, degraded) from
	// "configured but broken" (a mistake worth reporting).
	errNoMasterKey = errors.New("no master key configured")
)

// Vault seals and opens credentials with envelope encryption. The zero value
// is not usable; build one with New, Load or NewDisabled.
type Vault struct {
	mu           sync.RWMutex
	current      []byte
	previous     []byte
	currentAEAD  cipher.AEAD
	previousAEAD cipher.AEAD
	keyFile      string
}

// New builds an enabled vault from a 32-byte master key.
func New(masterKey []byte) (*Vault, error) {
	if len(masterKey) != KeySize {
		return nil, fmt.Errorf("vault.New: master key must be %d bytes, got %d", KeySize, len(masterKey))
	}
	key := make([]byte, KeySize)
	copy(key, masterKey)
	aead, err := newGCM(key)
	if err != nil {
		ZeroBytes(key)
		return nil, fmt.Errorf("vault.New: %w", err)
	}
	return &Vault{current: key, currentAEAD: aead}, nil
}

// NewDisabled returns a vault that never seals. Reads pass through, so an
// install without a master key keeps working exactly as it did before.
func NewDisabled() *Vault { return &Vault{} }

// Load returns the vault for this install. ROUTER_MASTER_KEY wins; without it
// the key lives in <dataDir>/master.key, created on the first start.
//
// Every problem is an error, never a silent fall back to storing plaintext.
// needsExistingKey says the database already holds sealed values: a fresh key
// could not open them, so a missing key file must stop the start instead of
// being replaced.
func Load(dataDir string, needsExistingKey bool) (*Vault, error) {
	key, err := masterKeyFromEnv(MasterKeyEnv)
	if err == nil {
		aead, err := newGCM(key)
		if err != nil {
			ZeroBytes(key)
			return nil, fmt.Errorf("vault: %w", err)
		}
		v := &Vault{current: key, currentAEAD: aead}
		loadPreviousMasterKey(v)
		return v, nil
	}
	if !errors.Is(err, errNoMasterKey) {
		return nil, fmt.Errorf("vault: %w (generate one with: openssl rand -base64 32)", err)
	}
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return nil, fmt.Errorf("vault: neither %s nor a data directory is configured", MasterKeyEnv)
	}

	keyPath := filepath.Join(dir, MasterKeyFilename)
	raw, err := atomicfile.ReadPrivate(keyPath)
	switch {
	case err == nil:
		v, err := parseKeyFile(raw)
		if err != nil {
			return nil, fmt.Errorf("vault: %s is damaged; restore it from a backup: %w", keyPath, err)
		}
		v.keyFile = keyPath
		if v.previous == nil {
			loadPreviousMasterKey(v)
		}
		return v, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("vault: read %s: %w", keyPath, err)
	case needsExistingKey:
		return nil, fmt.Errorf("%w: restore %s, or set %s to the key used before", ErrKeyMissing, keyPath, MasterKeyEnv)
	}

	key = make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("vault: generate master key: %w", err)
	}
	aead, err := newGCM(key)
	if err != nil {
		ZeroBytes(key)
		return nil, fmt.Errorf("vault: %w", err)
	}
	v := &Vault{current: key, currentAEAD: aead, keyFile: keyPath}
	if err := v.writeKeyFile(key, nil); err != nil {
		return nil, fmt.Errorf("vault: store master key: %w", err)
	}
	log.Warn("vault", "generated local master key; move it to "+MasterKeyEnv+" outside DATA_DIR to separate backups from the key",
		"path", keyPath)
	return v, nil
}

// parseKeyFile reads the current key and, after a rotation, the retired one
// from the second line.
func parseKeyFile(raw []byte) (*Vault, error) {
	lines := strings.Fields(string(raw))
	if len(lines) == 0 || len(lines) > 2 {
		return nil, fmt.Errorf("expected one or two keys, found %d", len(lines))
	}
	v := &Vault{}
	for i, line := range lines {
		key, err := DecodeMasterKey(line)
		if err != nil {
			return nil, err
		}
		aead, err := newGCM(key)
		if err != nil {
			ZeroBytes(key)
			return nil, err
		}
		if i == 0 {
			v.current = key
			v.currentAEAD = aead
		} else {
			v.previous = key
			v.previousAEAD = aead
		}
	}
	return v, nil
}

func (v *Vault) writeKeyFile(current, previous []byte) error {
	content := base64.StdEncoding.EncodeToString(current) + "\n"
	if len(previous) == KeySize {
		content += base64.StdEncoding.EncodeToString(previous) + "\n"
	}
	return atomicfile.WriteFile(v.keyFile, []byte(content), constants.FilePermKey)
}

func loadPreviousMasterKey(v *Vault) {
	prev, err := masterKeyFromEnv(PreviousMasterKeyEnv)
	switch {
	case err == nil:
		aead, aerr := newGCM(prev)
		if aerr != nil {
			ZeroBytes(prev)
			log.Warn("vault", "previous master key unusable; rotations are not reversible",
				"env", PreviousMasterKeyEnv, "error", aerr)
			return
		}
		v.previous = prev
		v.previousAEAD = aead
	case !errors.Is(err, errNoMasterKey):
		log.Warn("vault", "previous master key unusable; rotations are not reversible",
			"env", PreviousMasterKeyEnv, "error", err)
	}
}

// KeyInFile reports that the master key lives in DATA_DIR, where a rotation
// saves the new one. Otherwise it comes from the environment, and whoever
// rotates it has to change it there before the next start.
func (v *Vault) KeyInFile() bool { return v != nil && v.keyFile != "" }

func (v *Vault) Enabled() bool {
	if v == nil {
		return false
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.current) == KeySize
}

func (v *Vault) Seal(plaintext string) (string, string, error) {
	return v.SealWithAAD(plaintext, nil)
}

// currentAndPreviousAEADs returns the pre-built GCM AEAD instances for the
// current and previous master keys under a read lock. cipher.AEAD from
// crypto/cipher.NewGCM is safe for concurrent use by multiple goroutines, so
// reusing it avoids per-call KEK copies and AES key-schedule expansion.
func (v *Vault) currentAndPreviousAEADs() (cur, prev cipher.AEAD, err error) {
	v.mu.RLock()
	cur = v.currentAEAD
	prev = v.previousAEAD
	curMissing := cur == nil && len(v.current) == KeySize
	prevMissing := prev == nil && len(v.previous) == KeySize
	var curKey, prevKey []byte
	if curMissing {
		curKey = make([]byte, KeySize)
		copy(curKey, v.current)
	}
	if prevMissing {
		prevKey = make([]byte, KeySize)
		copy(prevKey, v.previous)
	}
	v.mu.RUnlock()
	if curMissing {
		defer ZeroBytes(curKey)
		if cur, err = newGCM(curKey); err != nil {
			return nil, nil, err
		}
	}
	if prevMissing {
		defer ZeroBytes(prevKey)
		if prev, err = newGCM(prevKey); err != nil {
			return nil, nil, err
		}
	}
	return cur, prev, nil
}

// SealWithAAD encrypts plaintext with a fresh DEK and wraps the DEK under the
// current master key, binding both AEAD tags to aad when non-empty.
func (v *Vault) SealWithAAD(plaintext string, aad []byte) (string, string, error) {
	plainBytes := []byte(plaintext)
	defer ZeroBytes(plainBytes)
	return v.SealBytesWithAAD(plainBytes, aad)
}

// SealBytesWithAAD encrypts plaintext bytes with a fresh DEK and wraps the DEK
// under the pre-built current master key AEAD. Callers own plaintext; this
// method does not mutate plaintext.
func (v *Vault) SealBytesWithAAD(plaintext, aad []byte) (string, string, error) {
	if v == nil {
		return "", "", ErrDisabled
	}
	curAEAD, _, err := v.currentAndPreviousAEADs()
	if err != nil {
		return "", "", fmt.Errorf("vault.Seal: %w", err)
	}
	if curAEAD == nil {
		return "", "", ErrDisabled
	}

	var dek [KeySize]byte
	defer ZeroBytes(dek[:])
	if _, err := rand.Read(dek[:]); err != nil {
		return "", "", fmt.Errorf("vault.Seal: read DEK: %w", err)
	}
	sealed, err := sealWithAAD(dek[:], plaintext, aad)
	if err != nil {
		return "", "", fmt.Errorf("vault.Seal: %w", err)
	}
	wrapped, err := sealWithAEAD(curAEAD, dek[:], aad)
	if err != nil {
		return "", "", fmt.Errorf("vault.Seal: wrap DEK: %w", err)
	}
	return base64.StdEncoding.EncodeToString(wrapped),
		base64.StdEncoding.EncodeToString(sealed), nil
}

func (v *Vault) Open(wrappedDEK, ciphertext string) (string, error) {
	return v.OpenWithAAD(wrappedDEK, ciphertext, nil)
}

// OpenWithAAD decrypts a sealed credential. When aad is non-empty, it tries
// AAD-bound opening first and falls back to nil-AAD for rows sealed before AAD
// binding was introduced.
func (v *Vault) OpenWithAAD(wrappedDEK, ciphertext string, aad []byte) (string, error) {
	if wrappedDEK == "" {
		return ciphertext, nil
	}
	if v == nil {
		return "", ErrDisabled
	}
	curAEAD, prevAEAD, err := v.currentAndPreviousAEADs()
	if err != nil {
		return "", fmt.Errorf("vault.Open: %w", err)
	}
	// A vault carrying only the retired key can still read: that is the state
	// of a process that booted before the new key was exported.
	if curAEAD == nil && prevAEAD == nil {
		return "", ErrDisabled
	}
	dek, usedAAD, err := unwrapDEKWithAEADs(curAEAD, prevAEAD, wrappedDEK, aad)
	if err != nil {
		return "", err
	}
	defer ZeroBytes(dek)
	raw, err := decodeBase64(ciphertext)
	if err != nil {
		return "", fmt.Errorf("vault.Open: %w", err)
	}
	plain, err := openWithAAD(dek, raw, usedAAD)
	if err != nil && len(usedAAD) > 0 {
		plain, err = openWithAAD(dek, raw, nil)
	}
	if err != nil {
		return "", fmt.Errorf("vault.Open: %w", err)
	}
	out := string(plain)
	ZeroBytes(plain)
	return out, nil
}

func (v *Vault) Rotate(newMasterKey []byte) error {
	if v == nil {
		return ErrDisabled
	}
	if len(newMasterKey) != KeySize {
		return fmt.Errorf("vault.Rotate: master key must be %d bytes, got %d", KeySize, len(newMasterKey))
	}
	key := make([]byte, KeySize)
	copy(key, newMasterKey)
	newAEAD, err := newGCM(key)
	if err != nil {
		ZeroBytes(key)
		return fmt.Errorf("vault.Rotate: %w", err)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.current) != KeySize {
		ZeroBytes(key)
		return ErrDisabled
	}
	if v.keyFile != "" {
		// Both keys go to disk: rows still under the old one stay readable if
		// the process dies before they are moved.
		if err := v.writeKeyFile(key, v.current); err != nil {
			ZeroBytes(key)
			return fmt.Errorf("vault.Rotate: persist master key: %w", err)
		}
	}
	v.previous = v.current
	v.previousAEAD = v.currentAEAD
	v.current = key
	v.currentAEAD = newAEAD
	return nil
}

func (v *Vault) Rewrap(wrappedDEK string, newMasterKey []byte) (string, error) {
	return v.RewrapWithAAD(wrappedDEK, newMasterKey, nil)
}

func (v *Vault) RewrapWithAAD(wrappedDEK string, newMasterKey []byte, aad []byte) (string, error) {
	if v == nil {
		return "", ErrDisabled
	}
	if len(newMasterKey) != KeySize {
		return "", fmt.Errorf("vault.Rewrap: master key must be %d bytes, got %d", KeySize, len(newMasterKey))
	}
	curAEAD, prevAEAD, err := v.currentAndPreviousAEADs()
	if err != nil {
		return "", fmt.Errorf("vault.Rewrap: %w", err)
	}
	if curAEAD == nil {
		return "", ErrDisabled
	}

	dek, _, err := unwrapDEKWithAEADs(curAEAD, prevAEAD, wrappedDEK, aad)
	if err != nil {
		return "", err
	}
	defer ZeroBytes(dek)
	wrapped, err := sealWithAAD(newMasterKey, dek, aad)
	if err != nil {
		return "", fmt.Errorf("vault.Rewrap: %w", err)
	}
	return base64.StdEncoding.EncodeToString(wrapped), nil
}

func unwrapDEKWithAEADs(current, previous cipher.AEAD, wrappedDEK string, aad []byte) ([]byte, []byte, error) {
	raw, err := decodeBase64(wrappedDEK)
	if err != nil {
		return nil, nil, fmt.Errorf("vault.unwrapDEK: %w", err)
	}
	if current != nil {
		if dek, err := openWithAEAD(current, raw, aad); err == nil {
			return dek, aad, nil
		}
		if len(aad) > 0 {
			if dek, err := openWithAEAD(current, raw, nil); err == nil {
				return dek, nil, nil
			}
		}
	}
	if previous != nil {
		if dek, err := openWithAEAD(previous, raw, aad); err == nil {
			return dek, aad, nil
		}
		if len(aad) > 0 {
			if dek, err := openWithAEAD(previous, raw, nil); err == nil {
				return dek, nil, nil
			}
		}
	}
	return nil, nil, fmt.Errorf("vault.unwrapDEK: %w", ErrTampered)
}

func sealWithAEAD(gcm cipher.AEAD, plaintext, aad []byte) ([]byte, error) {
	ns := gcm.NonceSize()
	buf := make([]byte, ns, ns+len(plaintext)+gcm.Overhead())
	if _, err := rand.Read(buf[:ns]); err != nil {
		return nil, fmt.Errorf("read nonce: %w", err)
	}
	return gcm.Seal(buf, buf[:ns], plaintext, aad), nil
}

func openWithAEAD(gcm cipher.AEAD, sealed, aad []byte) ([]byte, error) {
	ns := gcm.NonceSize()
	if len(sealed) < ns {
		return nil, ErrTampered
	}
	plain, err := gcm.Open(nil, sealed[:ns], sealed[ns:], aad)
	if err != nil {
		return nil, ErrTampered
	}
	return plain, nil
}

func sealWithAAD(key, plaintext, aad []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	return sealWithAEAD(gcm, plaintext, aad)
}

func openWithAAD(key, sealed, aad []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	return openWithAEAD(gcm, sealed, aad)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("new GCM: %w", err)
	}
	return gcm, nil
}

func decodeBase64(s string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("decode base64: %w", err)
	}
	return raw, nil
}

// DecodeMasterKey decodes a base64 32-byte master key supplied by an operator,
// for the rotation endpoint. It applies the same length rule as the
// environment path so a key that would be rejected at boot is rejected here
// too, instead of sealing every future credential under an unusable key.
func DecodeMasterKey(encoded string) ([]byte, error) {
	raw := strings.TrimSpace(encoded)
	if raw == "" {
		return nil, errNoMasterKey
	}
	key, err := decodeBase64(raw)
	if err != nil {
		return nil, fmt.Errorf("masterKey: %w", err)
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("masterKey must decode to %d bytes, got %d", KeySize, len(key))
	}
	return key, nil
}

func masterKeyFromEnv(name string) ([]byte, error) {
	raw, ok := lookupEnv(name)
	if !ok {
		return nil, errNoMasterKey
	}
	key, err := decodeBase64(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("%s must decode to %d bytes, got %d", name, KeySize, len(key))
	}
	return key, nil
}

func lookupEnv(name string) (string, bool) {
	raw := strings.TrimSpace(os.Getenv(name))
	return raw, raw != ""
}
