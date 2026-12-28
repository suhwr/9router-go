package secretpolicy

import "testing"

func TestCheckPassword(t *testing.T) {
	weak := []string{
		"", "short1!", "123456789012", "Password1234!", "P@ssw0rd1234", "adminadminadmin",
		"admin-admin-admin", "qwertyuiop123", "change-me-please", "aaaaaaaaaaaa", "9router-admin", "rahasia12345",
	}
	for _, p := range weak {
		if CheckPassword(p) == nil {
			t.Errorf("CheckPassword(%q) accepted a guessable password", p)
		}
	}
	for _, p := range []string{"kopi-hitam-tanpa-gula-71", "correct horse battery", "Xk7#pQ2vLm9z", "sandi panjang sekali"} {
		if err := CheckPassword(p); err != nil {
			t.Errorf("CheckPassword(%q) = %v, want nil", p, err)
		}
	}
}

func TestCheckSigningSecret(t *testing.T) {
	for _, s := range []string{"", "short", "change-me-to-a-long-random-secret", "abababababababababababababababababab"} {
		if CheckSigningSecret(s) == nil {
			t.Errorf("CheckSigningSecret(%q) accepted a guessable secret", s)
		}
	}
	for _, s := range []string{"4f1c9a7be2d85360c1f7ab94e6d20835", "vN3qk0c2Yw8uZb7TtR5mLxE1oJ9sHfDa+/A="} {
		if err := CheckSigningSecret(s); err != nil {
			t.Errorf("CheckSigningSecret(%q) = %v, want nil", s, err)
		}
	}
}
