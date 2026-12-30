//go:build linux

package app

import (
	"os"
	"strings"
	"syscall"
)

const prSetDumpable = 4

// hardenProcess disables Linux core dumps and non-privileged ptrace attachment
// via PR_SET_DUMPABLE=0 so process memory holding vault DEKs or cached tokens
// cannot be dumped on crash or attached by sibling UID processes. Skipped when
// PPROF_ENABLED=true for operator profiling sessions.
func hardenProcess() {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("PPROF_ENABLED")), "true") {
		return
	}
	_, _, _ = syscall.Syscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0)
}
