package childenv

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// AllowEnv names the programs a running gateway may start, separated by commas.
// It comes from the service configuration, which no request can change.
const AllowEnv = "ALLOW_PROGRAMS"

// ErrLocked is what starting a program returns while the gateway serves requests.
var ErrLocked = errors.New("programs are turned off on this gateway")

var allowed atomic.Pointer[map[string]bool]

// Lock refuses every program not named in list, for the rest of the process.
// The server calls it before it accepts requests; commands typed on the machine
// never do.
func Lock(list string) {
	names := map[string]bool{}
	for name := range strings.SplitSeq(list, ",") {
		if name = strings.TrimSpace(name); name != "" {
			names[programName(name)] = true
		}
	}
	allowed.Store(&names)
}

// Locked reports whether Lock was called.
func Locked() bool { return allowed.Load() != nil }

// Check returns ErrLocked when name may not be started.
func Check(name string) error {
	names := allowed.Load()
	if names == nil || (*names)[programName(name)] {
		return nil
	}
	return fmt.Errorf("%w: its owner can add %q to %s in the service configuration", ErrLocked, programName(name), AllowEnv)
}

func programName(path string) string {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe")
}
