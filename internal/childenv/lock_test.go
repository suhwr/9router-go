package childenv

import (
	"errors"
	"os"
	"testing"
)

func TestALockedGatewayStartsOnlyAllowedPrograms(t *testing.T) {
	t.Cleanup(func() { allowed.Store(nil) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func() error { return Command(t.Context(), exe, "-test.run=^$").Run() }
	if err := run(); err != nil {
		t.Fatalf("unlocked: %v", err)
	}
	Lock("")
	if err := run(); !errors.Is(err, ErrLocked) {
		t.Errorf("locked: %v, want ErrLocked", err)
	}
	Lock("ffmpeg")
	if err := run(); !errors.Is(err, ErrLocked) {
		t.Errorf("another program allowed: %v, want ErrLocked", err)
	}
	Lock(" ffmpeg , " + programName(exe))
	if err := run(); err != nil {
		t.Errorf("allowed by name: %v", err)
	}
}
