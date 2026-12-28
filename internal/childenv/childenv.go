// Package childenv starts helper programs without the gateway's own secrets.
package childenv

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// Command is exec.CommandContext for helper programs. While the gateway serves
// requests, starting a program its owner did not allow fails with ErrLocked.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = Environ()
	if err := Check(name); err != nil {
		cmd.Err = err
	}
	return cmd
}

// Environ is os.Environ without the gateway's own secrets.
func Environ() []string { return strip(os.Environ()) }

func strip(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return isSecret(strings.ToUpper(name))
	})
}

func isSecret(name string) bool {
	switch name {
	case "ROUTER_MASTER_KEY", "ROUTER_MASTER_KEY_PREVIOUS", "JWT_SECRET", "INITIAL_PASSWORD",
		"DATABASE_URL", "API_KEY_SECRET", "MACHINE_ID_SALT", "NINEROUTER_PEER_TOKEN", "ZCODE_PLAN_JWT":
		return true
	}
	return strings.HasSuffix(name, "_OAUTH_CLIENT_SECRET")
}
