package atomicfile

import (
	"os"

	"9router/proxy/internal/constants"
	"9router/proxy/internal/log"
)

// ReadPrivate reads a secret file and closes it to other users if an older
// release or a copy left it readable. Failing to tighten it is reported, not
// fatal: the gateway cannot start without the secret.
func ReadPrivate(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if fi, statErr := os.Stat(path); statErr == nil && fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, constants.FilePermKey); err != nil {
			log.Warn("atomicfile", "secret file is readable by other users", "path", path, "error", err)
		}
	}
	return data, nil
}
