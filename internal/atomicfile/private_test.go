package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReadPrivateClosesTheFileToOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix modes")
	}
	path := filepath.Join(t.TempDir(), "jwt-secret")
	if err := os.WriteFile(path, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := ReadPrivate(path)
	if err != nil || string(data) != "secret" {
		t.Fatalf("ReadPrivate = %q, %v", data, err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", fi.Mode().Perm())
	}
}
