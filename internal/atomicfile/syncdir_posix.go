//go:build !windows

package atomicfile

import (
	"9router/proxy/internal/log"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func syncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		log.Warn("atomicfile", "could not open directory for sync", "dir", dir, "error", err)
		return
	}
	defer func() { _ = f.Close() }()
	if err := f.Sync(); err != nil {
		if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) ||
			errors.Is(err, syscall.EBADF) || errors.Is(err, syscall.EPERM) {
			return // this filesystem cannot sync a directory; nothing to do
		}
		log.Warn("atomicfile", "directory sync failed", "dir", dir, "error", err)
	}
}

// keepOwner gives a replacement written by root the owner of the file (or
// directory) it lands in. `sudo 9router-go reset-password` would otherwise
// leave secrets the service itself can no longer read.
func keepOwner(tmp, target string) {
	if os.Geteuid() != 0 {
		return
	}
	info, err := os.Stat(target)
	if err != nil {
		if info, err = os.Stat(filepath.Dir(target)); err != nil {
			return
		}
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid == 0 && owner.Gid == 0 {
		return
	}
	if err := os.Chown(tmp, int(owner.Uid), int(owner.Gid)); err != nil {
		log.Warn("atomicfile", "could not keep the file owner", "path", target, "error", err)
	}
}
