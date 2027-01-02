package childenv

import (
	"errors"
	"testing"
)

func TestChildenvLockBlocksExternalRCESurfacesByDefault(t *testing.T) {
	t.Cleanup(func() { allowed.Store(nil) })

	Lock("")
	for _, prog := range []string{"cloudflared", "headroom", "claude", "opencode", "ffmpeg", "sh", "bash"} {
		if err := Check(prog); !errors.Is(err, ErrLocked) {
			t.Errorf("Check(%q) = %v, want ErrLocked with empty ALLOW_PROGRAMS", prog, err)
		}
	}

	Lock("cloudflared,ffmpeg")
	if err := Check("cloudflared"); err != nil {
		t.Errorf("Check(cloudflared) failed when explicitly allowed: %v", err)
	}
	if err := Check("headroom"); !errors.Is(err, ErrLocked) {
		t.Errorf("Check(headroom) = %v, want ErrLocked", err)
	}
}
