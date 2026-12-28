package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/urfave/cli/v2"

	"9router/proxy/internal/atomicfile"
	"9router/proxy/internal/audit"
	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/dashboard"
	"9router/proxy/internal/vault"
	"9router/proxy/internal/webchanges"
)

// allowWebChangesCommand opens the changes the dashboard refuses to everyone
// who is not on this machine.
func allowWebChangesCommand() *cli.Command {
	return &cli.Command{
		Name:  "allow-web-changes",
		Usage: "Let the dashboard move stored keys, change sign-in providers or restore a readable backup for a few minutes",
		Flags: []cli.Flag{
			&cli.IntFlag{Name: "minutes", Value: 15, Usage: "how long, at most 60"},
			&cli.BoolFlag{Name: "stop", Usage: "withdraw the permission now"},
		},
		Action: func(c *cli.Context) error {
			// A permission in the wrong directory would look like it worked.
			database, err := openGatewayDatabase()
			if err != nil {
				return err
			}
			_ = database.Close()
			dir := config.ResolveDataDir()
			if c.Bool("stop") {
				if err := webchanges.Stop(dir); err != nil {
					return err
				}
				fmt.Fprintln(c.App.Writer, "The permission is withdrawn.")
				return nil
			}
			until, err := webchanges.Allow(dir, time.Now(), time.Duration(c.Int("minutes"))*time.Minute)
			if err != nil {
				return err
			}
			fmt.Fprintf(c.App.Writer, "Allowed until %s. The dashboard still asks for the password.\n", until.Local().Format("15:04"))
			return nil
		},
	}
}

// rotateKeyCommand changes the master key. There is no web version: whoever
// chooses the key can read every backup made with it.
func rotateKeyCommand() *cli.Command {
	return &cli.Command{
		Name:  "rotate-key",
		Usage: "Replace the master key and move every stored secret and backup to the new one (stop the gateway first)",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "env-file", Usage: "the file that sets " + vault.MasterKeyEnv + " for the service"},
		},
		Action: func(c *cli.Context) error {
			if gatewayRunning() {
				return errors.New("the gateway is running; stop it first, or it keeps writing with the old key")
			}
			dir := config.ResolveDataDir()
			envFile := c.String("env-file")
			if envFile != "" {
				if err := loadKeysFrom(envFile); err != nil {
					return err
				}
			}
			database, err := openGatewayDatabase()
			if err != nil {
				return err
			}
			defer database.Close()
			repo := db.NewRepo(database)
			if err := repo.AttachVault(c.Context, dir); err != nil {
				return fmt.Errorf("%w (name the file that sets %s with --env-file)", err, vault.MasterKeyEnv)
			}
			if envFile == "" && !repo.Vault().KeyInFile() {
				return fmt.Errorf("%s is set outside the data directory; name the file that sets it with --env-file", vault.MasterKeyEnv)
			}
			moved, backups, err := rotateKey(c.Context, repo, dir, envFile)
			if err != nil {
				return err
			}
			out := c.App.Writer
			fmt.Fprintf(out, "The master key was replaced. Stored secrets moved: %d. Backups moved: %d.\n", moved, backups)
			where := envFile
			if where == "" {
				where = filepath.Join(dir, vault.MasterKeyFilename)
			}
			fmt.Fprintf(out, "Start the gateway, check that it works, and keep a copy of %s in a safe place.\n", where)
			fmt.Fprintln(out, "The file also holds the old key, which opens backups you downloaded earlier. Download a new backup, then delete the old key from it.")
			return nil
		},
	}
}

func gatewayRunning() bool {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(config.LoadConfig().Port))
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func envFileValue(content []byte, name string) (value string, found int) {
	for line := range strings.Lines(string(content)) {
		key, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.TrimSpace(key) == name {
			value, found = strings.Trim(strings.TrimSpace(v), `"'`), found+1
		}
	}
	return value, found
}

// loadKeysFrom uses the keys the service uses, whatever this shell has set.
func loadKeysFrom(path string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	current, found := envFileValue(content, vault.MasterKeyEnv)
	if found != 1 {
		return fmt.Errorf("%s sets %s %d times; it has to be there exactly once", path, vault.MasterKeyEnv, found)
	}
	previous, _ := envFileValue(content, vault.PreviousMasterKeyEnv)
	return errors.Join(os.Setenv(vault.MasterKeyEnv, current), os.Setenv(vault.PreviousMasterKeyEnv, previous))
}

// withKeys returns content with both keys set and every other line unchanged.
func withKeys(content []byte, current, previous string) []byte {
	var out bytes.Buffer
	for line := range strings.Lines(string(content)) {
		key, _, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch strings.TrimSpace(key) {
		case vault.MasterKeyEnv, vault.PreviousMasterKeyEnv:
			continue
		}
		out.WriteString(strings.TrimRight(line, "\n") + "\n")
	}
	fmt.Fprintf(&out, "%s=%s\n%s=%s\n", vault.MasterKeyEnv, current, vault.PreviousMasterKeyEnv, previous)
	return out.Bytes()
}

// rotateKey replaces the master key. Both keys reach the disk before anything
// is re-encrypted, so the gateway can open its data whenever this is interrupted.
func rotateKey(ctx context.Context, repo *db.Repo, dir, envFile string) (moved, backups int, err error) {
	newKey := make([]byte, vault.KeySize)
	if _, err := rand.Read(newKey); err != nil {
		return 0, 0, err
	}
	var original []byte
	if envFile != "" {
		if original, err = os.ReadFile(envFile); err != nil {
			return 0, 0, err
		}
		currentText, _ := envFileValue(original, vault.MasterKeyEnv)
		current, err := vault.DecodeMasterKey(currentText)
		if err != nil {
			return 0, 0, err
		}
		if previous, _ := envFileValue(original, vault.PreviousMasterKeyEnv); previous != "" {
			// An earlier change may have stopped halfway. Finish it, because only
			// two keys fit in the file.
			if err := finishRotation(ctx, repo, dir, current); err != nil {
				return 0, 0, err
			}
		}
		// The audit log is signed with a key derived from this one.
		if err := repo.RetireAuditKey(audit.DeriveKey(current)); err != nil {
			return 0, 0, err
		}
		next := withKeys(original, base64.StdEncoding.EncodeToString(newKey), currentText)
		if err := atomicfile.WriteFile(envFile, next, 0o600); err != nil {
			return 0, 0, err
		}
	} else if err := finishRotation(ctx, repo, dir, nil); err != nil {
		return 0, 0, err
	}
	old := repo.Vault()
	moved, failures, err := repo.RotateMasterKey(ctx, newKey)
	if err == nil && len(failures) > 0 {
		err = fmt.Errorf("these secrets do not open with the current key: %s", strings.Join(failures, ", "))
	}
	if err != nil {
		if original != nil {
			if undo := atomicfile.WriteFile(envFile, original, 0o600); undo != nil {
				return 0, 0, errors.Join(err, fmt.Errorf("%s now holds both keys and still opens everything: %w", envFile, undo))
			}
		}
		return 0, 0, fmt.Errorf("the key was not changed: %w", err)
	}
	backups, err = dashboard.RewrapBackupFiles(old, dir, newKey)
	if err != nil {
		return moved, backups, fmt.Errorf("the key was changed, but some backups still need the old one, which stays in the key file: %w", err)
	}
	return moved, backups, nil
}

// finishRotation moves whatever still needs the previous key to the current
// one. A nil current means the keys live in the data directory.
func finishRotation(ctx context.Context, repo *db.Repo, dir string, current []byte) error {
	if current == nil {
		content, err := os.ReadFile(filepath.Join(dir, vault.MasterKeyFilename))
		if err != nil {
			return err
		}
		keys := strings.Fields(string(content))
		if len(keys) < 2 {
			return nil
		}
		if current, err = vault.DecodeMasterKey(keys[0]); err != nil {
			return err
		}
	}
	if _, err := dashboard.RewrapBackupFiles(repo.Vault(), dir, current); err != nil {
		return fmt.Errorf("some backups do not open with the keys in use; move them elsewhere first: %w", err)
	}
	_, failures, err := repo.RotateMasterKey(ctx, current)
	if err == nil && len(failures) > 0 {
		err = fmt.Errorf("these secrets do not open with the current key: %s", strings.Join(failures, ", "))
	}
	return err
}
