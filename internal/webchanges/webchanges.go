// Package webchanges holds the owner's permission for the web changes that can
// take the gateway over: sending stored keys to another server, letting other
// people in, or erasing the traces.
//
// The permission is a file only a command on the gateway machine creates. It
// is not a setting, so neither a session, a password nor a restored backup can
// give it.
package webchanges

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"9router/proxy/internal/atomicfile"
)

const (
	filename = "web-changes-allowed-until"
	// MaxDuration bounds how long the door can stay open when it is forgotten.
	MaxDuration = time.Hour
)

func path(dataDir string) string { return filepath.Join(dataDir, filename) }

// Allow opens the door for d.
func Allow(dataDir string, now time.Time, d time.Duration) (time.Time, error) {
	if d <= 0 || d > MaxDuration {
		return time.Time{}, fmt.Errorf("choose between 1 and %d minutes", int(MaxDuration.Minutes()))
	}
	until := now.Add(d).UTC().Truncate(time.Second)
	return until, atomicfile.WriteFile(path(dataDir), []byte(until.Format(time.RFC3339)+"\n"), 0o600)
}

// Stop closes the door before its time.
func Stop(dataDir string) error {
	if err := os.Remove(path(dataDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Allowed reports whether the door is open. Anything unexpected keeps it shut.
func Allowed(dataDir string, now time.Time) bool {
	info, err := os.Lstat(path(dataDir))
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return false
	}
	raw, err := os.ReadFile(path(dataDir))
	if err != nil {
		return false
	}
	until, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	return err == nil && now.Before(until) && until.Sub(now) <= MaxDuration
}
