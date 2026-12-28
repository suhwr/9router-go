//go:build !windows

package log

import "os"

// fileMu serializes rotation attempts for the process-wide sink.
func renameAppLog(path, archive string) bool {
	_, err := os.Lstat(archive)
	return os.IsNotExist(err) && os.Rename(path, archive) == nil
}

func openAppLogWriter(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		// A log written by an older version was readable by every account.
		_ = f.Chmod(0o600)
	}
	return f, err
}
