package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	json "encoding/json/v2"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/urfave/cli/v2"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
	"9router/proxy/internal/vault"
)

const minPasswordLength = 12

// resetPasswordCommand is the only way to recover a forgotten dashboard
// password. It needs write access to the database file, so nobody can reach it
// over the network.
func resetPasswordCommand() *cli.Command {
	return &cli.Command{
		Name:  "reset-password",
		Usage: "Set a new dashboard password on this machine and sign out every session",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "stdin", Usage: "read the new password from standard input instead of generating one"},
		},
		Action: func(c *cli.Context) error {
			database, err := openGatewayDatabase()
			if err != nil {
				return err
			}
			defer database.Close()

			password, generated := "", !c.Bool("stdin")
			if generated {
				if password, err = generatePassword(); err != nil {
					return err
				}
			} else if password, err = readPasswordLine(c.App.Reader); err != nil {
				return err
			}
			if err := setDashboardPassword(db.NewRepo(database), password); err != nil {
				return err
			}
			if generated {
				fmt.Fprintf(c.App.Writer, "New dashboard password: %s\nIt is not shown again.\n", password)
			}
			fmt.Fprintln(c.App.Writer, "Password changed. Restart the gateway to sign out open sessions now; otherwise they end at the next login.")
			return nil
		},
	}
}

// exportKeysCommand replaces the browser export of raw provider keys.
func exportKeysCommand() *cli.Command {
	return &cli.Command{
		Name:      "export-keys",
		Usage:     "Print the stored credentials of one provider on this machine",
		ArgsUsage: "<provider>",
		Action: func(c *cli.Context) error {
			if c.NArg() != 1 {
				return cli.Exit("usage: export-keys <provider>", 2)
			}
			database, err := openGatewayDatabase()
			if err != nil {
				return err
			}
			defer database.Close()
			repo := db.NewRepo(database)
			repo.SetVault(vault.NewFromEnv())
			return printProviderKeys(c.App.Writer, repo, c.Args().First())
		},
	}
}

func printProviderKeys(w io.Writer, repo *db.Repo, provider string) error {
	conns, err := repo.GetProviderConnections(provider, false)
	if err != nil {
		return err
	}
	for _, conn := range conns {
		var data map[string]any
		_ = json.Unmarshal([]byte(conn.Data), &data)
		key, _ := data["apiKey"].(string)
		if key == "" {
			key, _ = data["accessToken"].(string)
		}
		if key == "" {
			if sealed, err := repo.ConnectionIsSealed(context.Background(), conn.ID); err == nil && sealed {
				return fmt.Errorf("credentials are encrypted: run this with %s set, as the service does", vault.MasterKeyEnv)
			}
		}
		name := conn.ID
		if conn.Name != nil && *conn.Name != "" {
			name = *conn.Name
		}
		fmt.Fprintf(w, "%s\t%s\n", name, key)
	}
	return nil
}

func openGatewayDatabase() (*sql.DB, error) {
	path := config.LoadConfig().DatabasePath
	// Opening a missing file would create an empty database and report success.
	if !strings.Contains(path, "://") {
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("gateway database not found (set DATA_DIR to the service's data directory): %w", err)
		}
	}
	return db.OpenDatabase(path)
}

func setDashboardPassword(repo *db.Repo, password string) error {
	if len(password) < minPasswordLength {
		return fmt.Errorf("password must be at least %d characters", minPasswordLength)
	}
	raw, err := repo.GetSettingsRaw()
	if err != nil {
		return err
	}
	hashed, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	return repo.UpdateSettingsRaw(map[string]any{
		"password":     hashed,
		"tokenVersion": auth.SessionTokenVersion(raw) + 1,
	})
}

func generatePassword() (string, error) {
	buf := make([]byte, 18)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func readPasswordLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
