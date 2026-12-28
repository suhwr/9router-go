package executor

import (
	"os"
	"path/filepath"
)

// opencodeHome is the isolated home directory the OpenCode CLI runs in. It
// holds the gateway's configuration (the client's own tools and the
// permission rules that keep the agent off the host filesystem) and the CLI's
// own state.
//
// The directory comes from OPENCODE_ACP_DATA_DIR and never from connection data,
// which is written over the web. It is shared: the CLI's own state is a cache,
// and the configuration is rewritten per turn.
func opencodeHome(req *Request) string {
	base := os.Getenv("OPENCODE_ACP_DATA_DIR")
	if base == "" {
		if xdg, ok := os.LookupEnv("XDG_DATA_HOME"); xdg != "" && ok {
			base = filepath.Join(xdg, "9router", "opencode-acp")
		} else if home, err := os.UserHomeDir(); err == nil {
			base = filepath.Join(home, ".local", "share", "9router", "opencode-acp")
		} else {
			base = filepath.Join(os.TempDir(), "9router-opencode-acp")
		}
	}
	return base
}

// opencodeWorkDir is the directory the ACP session runs in. The agent's own
// tools are denied by the permission ruleset, so the directory is only the
// session's cwd — it bounds what a session's own files would land in.
func opencodeWorkDir(req *Request) string {
	return opencodeHome(req)
}
