package childenv

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChildrenDoNotInheritTheGatewaySecrets(t *testing.T) {
	secrets := []string{
		"ROUTER_MASTER_KEY", "ROUTER_MASTER_KEY_PREVIOUS", "JWT_SECRET", "INITIAL_PASSWORD",
		"DATABASE_URL", "API_KEY_SECRET", "MACHINE_ID_SALT", "NINEROUTER_PEER_TOKEN", "CODEX_OAUTH_CLIENT_SECRET",
	}
	for _, name := range secrets {
		t.Setenv(name, "must-not-leak")
	}
	t.Setenv("HTTPS_PROXY", "http://proxy.test:3128")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := Command(t.Context(), exe, "-test.run=^TestPrintEnvironment$", "-test.v")
	cmd.Env = append(cmd.Env, "CHILDENV_PRINT=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if strings.Contains(string(out), "must-not-leak") {
		t.Errorf("a child process received a gateway secret:\n%s", out)
	}
	for _, wanted := range []string{"PATH=", "HTTPS_PROXY=http://proxy.test:3128"} {
		if !strings.Contains(string(out), wanted) {
			t.Errorf("the child lost %s", wanted)
		}
	}
}

func TestPrintEnvironment(t *testing.T) {
	if os.Getenv("CHILDENV_PRINT") == "" {
		t.Skip("helper for TestChildrenDoNotInheritTheGatewaySecrets")
	}
	t.Log(strings.Join(os.Environ(), "\n"))
}

func TestWindowsSpellingIsStrippedToo(t *testing.T) {
	got := strip([]string{"Router_Master_Key=x", "Path=y", "=C:=C:\\"})
	if !slices.Equal(got, []string{"Path=y", "=C:=C:\\"}) {
		t.Errorf("strip = %q", got)
	}
}

// exec.Command hands the whole environment to the child, so one forgotten call
// brings the leak back. Only the two places that start the gateway itself need
// its secrets.
func TestEveryChildProcessGoesThroughThisPackage(t *testing.T) {
	allowed := []string{"childenv/childenv.go", "daemon/daemon.go", "updater/updater_restart.go"}
	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if slices.Contains(allowed, filepath.ToSlash(rel)) {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			code, _, _ := strings.Cut(line, "//")
			if strings.Contains(code, "exec.Command(") || strings.Contains(code, "exec.CommandContext(") || strings.Contains(code, "os.Environ()") {
				t.Errorf("internal/%s:%d starts a child with the gateway's full environment", filepath.ToSlash(rel), i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
