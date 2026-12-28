package dashboard

import (
	"os"
	"testing"

	"9router/proxy/internal/testnet"
)

// ALLOW_PRIVATE_NETWORKING lets the handler tests reach their own httptest
// servers; testnet.Seal keeps those servers the only reachable destination.
// The data directory and the signing secret keep the tests away from the
// developer's own ~/.9router.
func TestMain(m *testing.M) {
	os.Setenv("ALLOW_PRIVATE_NETWORKING", "true")
	os.Setenv("JWT_SECRET", "dashboard-package-test-secret-0123456789")
	dir, err := os.MkdirTemp("", "dashboard-test-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("DATA_DIR", dir)
	testnet.Seal()
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
