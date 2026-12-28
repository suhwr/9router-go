package constants

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var openToOthers = regexp.MustCompile(`\b0o?(7[0-7][1-7]|7[1-7][0-7]|6[0-7][1-7]|6[1-7][0-7])\b|os\.Create\(`)

var quoted = regexp.MustCompile(`"[^"]*"`)

// Everything the gateway writes is for its own user: databases, logs, exports
// and client configs hold keys or prompts. A new file that other accounts may
// read has to be added here on purpose.
func TestFilesAreNotCreatedReadableByOtherAccounts(t *testing.T) {
	if FilePermDir != 0o700 || FilePermFile != 0o600 {
		t.Errorf("default modes are %o and %o, want 700 and 600", FilePermDir, FilePermFile)
	}
	public := []string{
		"changelogfrag/merge.go",      // the repository's own changelog
		"providers/catalog_sync.go",   // a public model list in the source tree
		"mitm/cert.go",                // the CA certificate, not its key
		"service/non_systemd.go",      // init scripts that must be executable
		"updater/updater_download.go", // the gateway program
	}
	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if slices.Contains(public, filepath.ToSlash(rel)) {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			code, _, _ := strings.Cut(quoted.ReplaceAllString(line, ""), "//")
			if openToOthers.MatchString(code) {
				t.Errorf("internal/%s:%d: %s", filepath.ToSlash(rel), i+1, strings.TrimSpace(code))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
