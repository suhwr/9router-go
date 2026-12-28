package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/urfave/cli/v2"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/dashboard"
	"9router/proxy/internal/vault"
)

// disableTotpCommand is the way back in after losing the authenticator app and
// the backup codes. Like reset-password it needs the database file.
func disableTotpCommand() *cli.Command {
	return &cli.Command{
		Name:  "disable-totp",
		Usage: "Turn off the authenticator code on this machine, for example after losing the phone",
		Action: func(c *cli.Context) error {
			database, err := openGatewayDatabase()
			if err != nil {
				return err
			}
			defer database.Close()
			if err := auth.TotpReset(db.NewRepo(database)); err != nil {
				return err
			}
			fmt.Fprintln(c.App.Writer, "The authenticator code is off. Sign in with your password and set it up again.")
			return nil
		},
	}
}

// openBackupCommand decrypts a backup the gateway encrypted. The dashboard can
// restore a snapshot directly; this is for reading one, or for the database
// copies older versions left behind.
func openBackupCommand() *cli.Command {
	return &cli.Command{
		Name:      "open-backup",
		Usage:     "Decrypt a backup file on this machine",
		ArgsUsage: "<backup file> <output file>",
		Action: func(c *cli.Context) error {
			if c.NArg() != 2 {
				return cli.Exit("usage: open-backup <backup file> <output file>", 2)
			}
			sealed, err := os.ReadFile(c.Args().Get(0))
			if err != nil {
				return err
			}
			v, err := vault.Load(config.ResolveDataDir(), true)
			if err != nil {
				return fmt.Errorf("%w (set %s as the service does)", err, vault.MasterKeyEnv)
			}
			plain, err := dashboard.OpenBackup(v, sealed)
			if err != nil {
				return fmt.Errorf("this backup does not open with the current master key: %w", err)
			}
			out, err := os.OpenFile(c.Args().Get(1), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			_, writeErr := out.Write(plain)
			if err := errors.Join(writeErr, out.Close()); err != nil {
				return err
			}
			fmt.Fprintf(c.App.Writer, "Wrote %s. It holds readable credentials: delete it when you are done.\n", out.Name())
			return nil
		},
	}
}
