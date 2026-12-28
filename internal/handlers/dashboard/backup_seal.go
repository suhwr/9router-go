package dashboard

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"9router/proxy/internal/atomicfile"
	"9router/proxy/internal/vault"
)

const (
	sealedBackupFormat = "9router-sealed-backup"
	backupPurpose      = "backup"
	// SealedCopySuffix marks an encrypted copy of a database file.
	SealedCopySuffix = ".sealed"
	// maxSealedFile bounds what is encrypted in memory in one go.
	maxSealedFile = 512 << 20
)

// sealedBackup is a snapshot on disk: useless without the master key, which is
// never part of it.
type sealedBackup struct {
	Format string `json:"format"`
	Data   string `json:"data"`
}

func sealBackup(v *vault.Vault, body []byte) ([]byte, error) {
	if !v.Enabled() {
		return body, nil
	}
	data, err := v.SealText(backupPurpose, string(body))
	if err != nil {
		return nil, fmt.Errorf("encrypt backup: %w", err)
	}
	return json.Marshal(sealedBackup{Format: sealedBackupFormat, Data: data})
}

// OpenBackup returns the readable content of a backup file. A backup that was
// never encrypted is returned as it is.
func OpenBackup(v *vault.Vault, body []byte) ([]byte, error) {
	if vault.IsSealedText(string(body[:min(len(body), 16)])) {
		plain, err := v.OpenText(backupPurpose, strings.TrimSpace(string(body)))
		return []byte(plain), err
	}
	var sealed sealedBackup
	if json.Unmarshal(body, &sealed) != nil || sealed.Format != sealedBackupFormat {
		return body, nil
	}
	plain, err := v.OpenText(backupPurpose, sealed.Data)
	return []byte(plain), err
}

// SealBackupFiles encrypts the readable backups older versions left in dataDir:
// the JSON snapshots, and the database copies taken before credentials were
// first encrypted. A readable file is replaced only after its encrypted copy
// has been read back and compared.
func SealBackupFiles(v *vault.Vault, dataDir string) error {
	if !v.Enabled() {
		return nil
	}
	var errs []error
	for _, path := range snapshotPaths(dataDir) {
		errs = append(errs, sealSnapshotFile(v, path))
	}
	for _, dir := range []string{dataDir, filepath.Join(dataDir, "db")} {
		copies, _ := filepath.Glob(filepath.Join(dir, "pre-vault-*.sqlite"))
		for _, path := range copies {
			errs = append(errs, sealDatabaseCopy(v, path))
		}
	}
	return errors.Join(errs...)
}

func snapshotPaths(dataDir string) []string {
	dir := filepath.Join(dataDir, backupsDirName)
	var paths []string
	for _, prefix := range []string{snapshotPrefixDaily, snapshotPrefixSafety} {
		files, err := listSnapshots(dir, prefix)
		if err != nil {
			continue // no backups yet
		}
		for _, file := range files {
			paths = append(paths, filepath.Join(dir, file.name))
		}
	}
	return paths
}

func sealSnapshotFile(v *vault.Vault, path string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	plain, err := OpenBackup(v, body)
	if err != nil || len(plain) != len(body) || !completeSnapshot(path) {
		return nil // already encrypted, or an interrupted write that holds nothing usable
	}
	sealed, err := sealBackup(v, body)
	if err != nil {
		return err
	}
	if check, err := OpenBackup(v, sealed); err != nil || string(check) != string(body) {
		return fmt.Errorf("encrypt %s: the copy does not read back", path)
	}
	return atomicfile.WriteFile(path, sealed, 0o600)
}

func sealDatabaseCopy(v *vault.Vault, path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	if info.Size() > maxSealedFile {
		return fmt.Errorf("%s holds readable credentials and is too large to encrypt here; move it to a safe place or delete it", path)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sealed, err := v.SealText(backupPurpose, string(body))
	if err != nil {
		return err
	}
	target := path + SealedCopySuffix
	if err := atomicfile.WriteFile(target, []byte(sealed), 0o600); err != nil {
		return err
	}
	stored, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	if check, err := OpenBackup(v, stored); err != nil || string(check) != string(body) {
		return fmt.Errorf("encrypt %s: the copy does not read back; the original was kept", path)
	}
	return os.Remove(path)
}

// RewrapBackupFiles moves the encrypted backups to newKey after a rotation, so
// the old key is not needed to restore them.
func RewrapBackupFiles(v *vault.Vault, dataDir string, newKey []byte) (moved int, err error) {
	var errs []error
	rewrite := func(path string, convert func([]byte) ([]byte, error)) {
		body, err := os.ReadFile(path)
		if err == nil {
			body, err = convert(body)
		}
		if err == nil && body != nil {
			err = atomicfile.WriteFile(path, body, 0o600)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
		} else if body != nil {
			moved++
		}
	}
	for _, path := range snapshotPaths(dataDir) {
		rewrite(path, func(body []byte) ([]byte, error) {
			var sealed sealedBackup
			if json.Unmarshal(body, &sealed) != nil || sealed.Format != sealedBackupFormat {
				return nil, nil
			}
			if sealed.Data, err = v.RewrapText(backupPurpose, sealed.Data, newKey); err != nil {
				return nil, err
			}
			return json.Marshal(sealed)
		})
	}
	for _, dir := range []string{dataDir, filepath.Join(dataDir, "db")} {
		copies, _ := filepath.Glob(filepath.Join(dir, "pre-vault-*.sqlite"+SealedCopySuffix))
		for _, path := range copies {
			rewrite(path, func(body []byte) ([]byte, error) {
				text, err := v.RewrapText(backupPurpose, string(body), newKey)
				return []byte(text), err
			})
		}
	}
	return moved, errors.Join(errs...)
}
