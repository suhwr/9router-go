package webchanges

import (
	"os"
	"testing"
	"time"
)

func TestPermissionExpiresAndCanBeWithdrawn(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	if Allowed(dir, now) {
		t.Fatal("open without a permission")
	}
	if _, err := Allow(dir, now, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if !Allowed(dir, now.Add(14*time.Minute)) {
		t.Error("closed before its time")
	}
	if Allowed(dir, now.Add(15*time.Minute)) {
		t.Error("still open after its time")
	}
	if err := Stop(dir); err != nil || Allowed(dir, now) {
		t.Errorf("still open after Stop: %v", err)
	}
	if err := Stop(dir); err != nil {
		t.Errorf("Stop without a permission: %v", err)
	}
}

func TestADamagedOrEndlessPermissionKeepsTheDoorShut(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	for name, content := range map[string]string{
		"empty": "", "text": "yes", "far future": now.Add(24 * time.Hour).UTC().Format(time.RFC3339),
	} {
		if err := os.WriteFile(path(dir), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if Allowed(dir, now) {
			t.Errorf("%s: open", name)
		}
	}
	for _, d := range []time.Duration{0, -time.Minute, 2 * time.Hour} {
		if _, err := Allow(dir, now, d); err == nil {
			t.Errorf("Allow accepted %v", d)
		}
	}
}
