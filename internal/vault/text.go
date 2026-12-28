package vault

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// textPrefix marks a value sealed by SealText. It is followed by the wrapped
// DEK and the ciphertext, both base64, separated by a colon.
const textPrefix = "9rv1:"

// IsSealedText reports whether s was written by SealText.
func IsSealedText(s string) bool { return strings.HasPrefix(s, textPrefix) }

// SealText encrypts plaintext into one self-contained string. purpose names
// where the value lives; the result opens only for the same purpose, so a
// sealed value cannot be moved to a place where it would be shown.
func (v *Vault) SealText(purpose, plaintext string) (string, error) {
	wrapped, ciphertext, err := v.SealWithAAD(plaintext, []byte(purpose))
	if err != nil {
		return "", err
	}
	return textPrefix + wrapped + ":" + ciphertext, nil
}

// OpenText reverses SealText. A value that was never sealed passes through, so
// rows written by older versions keep working until they are sealed.
func (v *Vault) OpenText(purpose, stored string) (string, error) {
	if !IsSealedText(stored) {
		return stored, nil
	}
	wrapped, ciphertext, err := splitText(stored)
	if err != nil {
		return "", err
	}
	if v == nil {
		return "", ErrDisabled
	}
	current, previous := v.keys()
	dek, usedAAD, err := unwrapDEKWithKeys(current, previous, wrapped, []byte(purpose))
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil || len(usedAAD) == 0 {
		return "", ErrTampered
	}
	plain, err := openWithAAD(dek, raw, usedAAD)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// RewrapText moves a sealed value to newMasterKey without decrypting it.
func (v *Vault) RewrapText(purpose, stored string, newMasterKey []byte) (string, error) {
	wrapped, ciphertext, err := splitText(stored)
	if err != nil {
		return "", err
	}
	rewrapped, err := v.RewrapWithAAD(wrapped, newMasterKey, []byte(purpose))
	if err != nil {
		return "", err
	}
	return textPrefix + rewrapped + ":" + ciphertext, nil
}

func splitText(stored string) (wrapped, ciphertext string, err error) {
	wrapped, ciphertext, ok := strings.Cut(strings.TrimPrefix(stored, textPrefix), ":")
	if !IsSealedText(stored) || !ok || wrapped == "" || ciphertext == "" {
		return "", "", fmt.Errorf("vault: not a sealed value")
	}
	return wrapped, ciphertext, nil
}

func (v *Vault) keys() (current, previous []byte) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return append([]byte(nil), v.current...), append([]byte(nil), v.previous...)
}

// FormHandoffPurpose is for a credential found on the gateway machine that a
// dashboard form carries back to create a connection. The browser holds it
// encrypted, and it opens nowhere else.
const FormHandoffPurpose = "connection-form"
