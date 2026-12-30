package vault

import (
	"crypto/rand"
	"testing"
)

func FuzzVaultOpenWithAAD(f *testing.F) {
	key := make([]byte, KeySize)
	_, _ = rand.Read(key)
	v, err := New(key)
	if err != nil {
		f.Fatalf("vault.New: %v", err)
	}
	w, ct, err := v.SealWithAAD("sk-seed-secret-123456", []byte("conn:row1:secret"))
	if err != nil {
		f.Fatalf("SealWithAAD: %v", err)
	}
	f.Add(w, ct, []byte("conn:row1:secret"))
	f.Add(w, ct, []byte("conn:row2:secret"))
	f.Add("not-base64!!!", ct, []byte("aad"))
	f.Add(w, "tampered", []byte(""))
	f.Add("", "", []byte(""))

	f.Fuzz(func(t *testing.T, wrappedDEK, ciphertext string, aad []byte) {
		if wrappedDEK == "" {
			return
		}
		plain, err := v.OpenWithAAD(wrappedDEK, ciphertext, aad)
		if err == nil && wrappedDEK == w && ciphertext == ct && string(aad) != "conn:row1:secret" {
			t.Fatalf("SECURITY BREACH: AAD mismatch opened secret %q with aad=%q", plain, aad)
		}
	})
}
