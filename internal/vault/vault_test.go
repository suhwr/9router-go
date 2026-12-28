package vault

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testKey(b byte) []byte {
	key := make([]byte, KeySize)
	for i := range key {
		key[i] = b
	}
	return key
}

func newTestVault(t *testing.T) *Vault {
	t.Helper()
	v, err := New(testKey(1))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return v
}

func TestNewRejectsWrongKeySize(t *testing.T) {
	for _, size := range []int{0, 16, 31, 33, 64} {
		if _, err := New(make([]byte, size)); err == nil {
			t.Errorf("New(%d bytes) accepted a key that is not AES-256", size)
		}
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	v := newTestVault(t)
	const secret = "sk-live-super-secret-value"

	wrapped, ciphertext, err := v.Seal(secret)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if wrapped == "" || ciphertext == "" {
		t.Fatal("Seal returned an empty wrapped DEK or ciphertext")
	}
	if strings.Contains(ciphertext, secret) {
		t.Error("ciphertext leaks the plaintext")
	}

	got, err := v.Open(wrapped, ciphertext)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got != secret {
		t.Errorf("Open = %q, want %q", got, secret)
	}
}

func TestSealIsNonDeterministic(t *testing.T) {
	v := newTestVault(t)
	const secret = "same-input"

	w1, c1, err := v.Seal(secret)
	if err != nil {
		t.Fatalf("Seal 1: %v", err)
	}
	w2, c2, err := v.Seal(secret)
	if err != nil {
		t.Fatalf("Seal 2: %v", err)
	}
	if c1 == c2 {
		t.Error("two Seals of the same plaintext produced identical ciphertext")
	}
	if w1 == w2 {
		t.Error("two Seals reused the same DEK")
	}
	for i, p := range []struct{ w, c string }{{w1, c1}, {w2, c2}} {
		got, err := v.Open(p.w, p.c)
		if err != nil {
			t.Fatalf("Open %d: %v", i, err)
		}
		if got != secret {
			t.Errorf("Open %d = %q, want %q", i, got, secret)
		}
	}
}

func TestOpenRejectsTamperedCiphertext(t *testing.T) {
	v := newTestVault(t)
	wrapped, ciphertext, err := v.Seal("secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	raw[len(raw)-1] ^= 0xff
	tampered := base64.StdEncoding.EncodeToString(raw)

	if _, err = v.Open(wrapped, tampered); !errors.Is(err, ErrTampered) {
		t.Errorf("Open(tampered) error = %v, want ErrTampered", err)
	}
}

func TestOpenRejectsForeignMasterKey(t *testing.T) {
	owner := newTestVault(t)
	stranger, err := New(testKey(9))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	wrapped, ciphertext, err := owner.Seal("secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err = stranger.Open(wrapped, ciphertext); !errors.Is(err, ErrTampered) {
		t.Errorf("Open with a foreign key error = %v, want ErrTampered", err)
	}
}

func TestOpenPassesThroughWhenNotSealed(t *testing.T) {
	v := newTestVault(t)
	const plaintext = "sk-stored-in-the-clear"
	got, err := v.Open("", plaintext)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got != plaintext {
		t.Errorf("Open(\"\", %q) = %q, want the ciphertext unchanged", plaintext, got)
	}
}

func TestDisabledVault(t *testing.T) {
	v := NewDisabled()
	if v.Enabled() {
		t.Fatal("NewDisabled reports itself as enabled")
	}
	if _, _, err := v.Seal("secret"); !errors.Is(err, ErrDisabled) {
		t.Errorf("Seal on a disabled vault = %v, want ErrDisabled", err)
	}
	// A disabled vault still reads plaintext rows so the path stays single.
	got, err := v.Open("", "plain")
	if err != nil || got != "plain" {
		t.Errorf("Open on a disabled vault = (%q, %v), want (%q, nil)", got, err, "plain")
	}
	if err = v.Rotate(testKey(2)); !errors.Is(err, ErrDisabled) {
		t.Errorf("Rotate on a disabled vault = %v, want ErrDisabled", err)
	}
}

func TestRotateKeepsOldCiphertextReadable(t *testing.T) {
	v := newTestVault(t)
	wrapped, ciphertext, err := v.Seal("secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	if err = v.Rotate(testKey(2)); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	got, err := v.Open(wrapped, ciphertext)
	if err != nil {
		t.Fatalf("Open after rotate: %v", err)
	}
	if got != "secret" {
		t.Errorf("Open after rotate = %q, want the original secret", got)
	}
	// A freshly sealed row is no longer openable by the retired key alone.
	w2, c2, err := v.Seal("second")
	if err != nil {
		t.Fatalf("Seal after rotate: %v", err)
	}
	oldOnly := &Vault{previous: v.previous}
	if _, err = oldOnly.Open(w2, c2); !errors.Is(err, ErrTampered) {
		t.Errorf("retired key opened a post-rotation row: %v", err)
	}
}

func TestRewrapOnlyTouchesTheDEK(t *testing.T) {
	v := newTestVault(t)
	wrapped, ciphertext, err := v.Seal("secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	newKey := testKey(7)
	rewrapped, err := v.Rewrap(wrapped, newKey)
	if err != nil {
		t.Fatalf("Rewrap: %v", err)
	}
	if rewrapped == wrapped {
		t.Error("Rewrap returned the same wrapped DEK")
	}

	// The new key alone opens the row: the ciphertext was never re-encrypted.
	fresh := &Vault{current: newKey}
	got, err := fresh.Open(rewrapped, ciphertext)
	if err != nil {
		t.Fatalf("Open with the new key: %v", err)
	}
	if got != "secret" {
		t.Errorf("Open = %q, want the original secret", got)
	}
	if _, err = fresh.Rewrap(rewrapped, []byte("short")); err == nil {
		t.Error("Rewrap accepted a key that is not AES-256")
	}
}

func TestLoadRefusesUnusableEnvKeys(t *testing.T) {
	for name, value := range map[string]string{
		"short key":  base64.StdEncoding.EncodeToString(testKey(1)[:8]),
		"not base64": "not base64!!",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(MasterKeyEnv, value)
			if _, err := Load(t.TempDir(), false); err == nil {
				t.Error("the key was accepted")
			}
		})
	}
}

func TestLoadUsesPreviousKeyForReads(t *testing.T) {
	old := testKey(3)
	v, err := New(old)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	wrapped, ciphertext, err := v.Seal("secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	t.Setenv(MasterKeyEnv, base64.StdEncoding.EncodeToString(testKey(4)))
	t.Setenv(PreviousMasterKeyEnv, base64.StdEncoding.EncodeToString(old))
	got, err := mustLoad(t, t.TempDir()).Open(wrapped, ciphertext)
	if err != nil {
		t.Fatalf("Open with the retired key in %s: %v", PreviousMasterKeyEnv, err)
	}
	if got != "secret" {
		t.Errorf("Open = %q, want the original secret", got)
	}
}

func TestOpenRejectsMalformedBase64(t *testing.T) {
	v := newTestVault(t)
	if _, err := v.Open("!!!not base64!!!", "also not base64"); err == nil {
		t.Error("Open accepted a wrapped DEK that is not base64")
	}
	if _, err := v.Open("aGVsbG8=", "!!!not base64!!!"); err == nil {
		t.Error("Open accepted a ciphertext that is not base64")
	}
}

func mustLoad(t *testing.T, dir string) *Vault {
	t.Helper()
	v, err := Load(dir, false)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return v
}

func TestLoad(t *testing.T) {
	t.Run("unset env auto-creates 0600 master.key and reloads it", func(t *testing.T) {
		t.Setenv(MasterKeyEnv, "")
		t.Setenv(PreviousMasterKeyEnv, "")
		dir := t.TempDir()

		v1 := mustLoad(t, dir)
		if !v1.Enabled() {
			t.Fatal("expected auto-created vault to be enabled")
		}
		keyPath := filepath.Join(dir, MasterKeyFilename)
		fi, err := os.Stat(keyPath)
		if err != nil {
			t.Fatalf("stat %s: %v", keyPath, err)
		}
		if fi.Mode().Perm() != 0600 {
			t.Errorf("master.key mode = %o, want 0600", fi.Mode().Perm())
		}

		wrapped, ciphertext, err := v1.Seal("secret-value")
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}

		v2 := mustLoad(t, dir)
		if !v2.Enabled() {
			t.Fatal("expected reloaded vault to be enabled")
		}
		got, err := v2.Open(wrapped, ciphertext)
		if err != nil {
			t.Fatalf("Open with reloaded key: %v", err)
		}
		if got != "secret-value" {
			t.Errorf("Open = %q, want secret-value", got)
		}
	})

	t.Run("env key takes precedence over master.key", func(t *testing.T) {
		dir := t.TempDir()
		fileKey := testKey(11)
		keyPath := filepath.Join(dir, MasterKeyFilename)
		if err := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(fileKey)+"\n"), 0600); err != nil {
			t.Fatalf("write key file: %v", err)
		}
		envKey := testKey(12)
		t.Setenv(MasterKeyEnv, base64.StdEncoding.EncodeToString(envKey))
		t.Setenv(PreviousMasterKeyEnv, "")

		vEnv := mustLoad(t, dir)
		wrapped, ciphertext, err := vEnv.Seal("env-secret")
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}

		fileVault, err := New(fileKey)
		if err != nil {
			t.Fatalf("New(fileKey): %v", err)
		}
		if _, err := fileVault.Open(wrapped, ciphertext); err == nil {
			t.Fatal("expected file key not to decrypt ciphertext sealed with env key")
		}
		expectedVault, err := New(envKey)
		if err != nil {
			t.Fatalf("New(envKey): %v", err)
		}
		got, err := expectedVault.Open(wrapped, ciphertext)
		if err != nil || got != "env-secret" {
			t.Fatalf("Open with env key = (%q, %v), want (env-secret, nil)", got, err)
		}
	})

	t.Run("malformed env key is refused without creating master.key", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(MasterKeyEnv, "not-valid-base64!!!")
		t.Setenv(PreviousMasterKeyEnv, "")

		if _, err := Load(dir, false); err == nil {
			t.Fatal("a malformed key must stop the start instead of storing plaintext")
		}
		keyPath := filepath.Join(dir, MasterKeyFilename)
		if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
			t.Fatalf("expected %s not to be created when env key is malformed, stat err=%v", keyPath, err)
		}
	})

	t.Run("rotate persists updated master.key", func(t *testing.T) {
		t.Setenv(MasterKeyEnv, "")
		t.Setenv(PreviousMasterKeyEnv, "")
		dir := t.TempDir()

		v := mustLoad(t, dir)
		wrapped, ciphertext, err := v.Seal("rotate-me")
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}

		newKey := testKey(21)
		rewrapped, err := v.Rewrap(wrapped, newKey)
		if err != nil {
			t.Fatalf("Rewrap: %v", err)
		}
		if err := v.Rotate(newKey); err != nil {
			t.Fatalf("Rotate: %v", err)
		}

		reloaded := mustLoad(t, dir)
		got, err := reloaded.Open(rewrapped, ciphertext)
		if err != nil {
			t.Fatalf("Open after reload of rotated key: %v", err)
		}
		if got != "rotate-me" {
			t.Errorf("Open = %q, want rotate-me", got)
		}
	})
}

func TestLoadRefusesADamagedKeyFile(t *testing.T) {
	t.Setenv(MasterKeyEnv, "")
	dir := t.TempDir()
	path := filepath.Join(dir, MasterKeyFilename)
	if err := os.WriteFile(path, []byte("truncated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, false); err == nil {
		t.Fatal("a damaged key file was accepted")
	}
	if raw, _ := os.ReadFile(path); string(raw) != "truncated" {
		t.Error("the damaged file was replaced; the operator may still repair it")
	}
}

// The process can die between storing the new key and moving the rows to it.
func TestInterruptedRotationKeepsOldValuesReadable(t *testing.T) {
	t.Setenv(MasterKeyEnv, "")
	t.Setenv(PreviousMasterKeyEnv, "")
	dir := t.TempDir()
	v := mustLoad(t, dir)
	sealed, err := v.SealText("place", "value")
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Rotate(testKey(5)); err != nil {
		t.Fatal(err)
	}
	if got, err := mustLoad(t, dir).OpenText("place", sealed); err != nil || got != "value" {
		t.Fatalf("OpenText after an interrupted rotation = %q, %v", got, err)
	}
}

func TestSealedTextOpensOnlyWhereItBelongs(t *testing.T) {
	v, err := New(testKey(1))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := v.SealText("settings/password", "value")
	if err != nil {
		t.Fatal(err)
	}
	if !IsSealedText(sealed) || strings.Contains(sealed, "value") {
		t.Fatalf("sealed = %q", sealed)
	}
	if got, err := v.OpenText("settings/password", sealed); err != nil || got != "value" {
		t.Errorf("OpenText = %q, %v", got, err)
	}
	if _, err := v.OpenText("settings/webhookUrl", sealed); err == nil {
		t.Error("a sealed value opened for another purpose")
	}
	// A credential column value has no purpose bound to it.
	wrapped, ciphertext, err := v.Seal("provider key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.OpenText("settings/webhookUrl", textPrefix+wrapped+":"+ciphertext); err == nil {
		t.Error("a provider credential opened as a setting")
	}
	if got, err := v.OpenText("settings/password", "plain"); err != nil || got != "plain" {
		t.Errorf("an unsealed value must pass through, got %q, %v", got, err)
	}
	moved, err := v.RewrapText("settings/password", sealed, testKey(2))
	if err != nil {
		t.Fatal(err)
	}
	other, _ := New(testKey(2))
	if got, err := other.OpenText("settings/password", moved); err != nil || got != "value" {
		t.Errorf("after rewrap = %q, %v", got, err)
	}
}
