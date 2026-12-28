package tunnel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
)

// The release this build downloads. The digests are part of the gateway, so a
// file swapped on the download page is refused. To move to a newer release,
// copy the SHA-256 values from its release notes.
const pinnedVersion = "2026.12.2"

var pinnedDigests = map[string]string{
	"cloudflared-darwin-amd64.tgz":  "f64432dc7b116f78f70853900cc2bb2fd8bc2d9b38acd704b23dcdce2cacfa97",
	"cloudflared-darwin-arm64.tgz":  "9a01239dc2fbdb1af4b7ea7230db612069ae2e6a2ca4466ee70e18b04b7156e3",
	"cloudflared-linux-386":         "ebd67ce26bd6853563b4c1d54ab08f9a48dae125a5de07fd3274c9e1dccc85a2",
	"cloudflared-linux-amd64":       "758796d8fdea3c095a6899865e50a7a80b99d12d63a6e0e881ac14dcb1da51c2",
	"cloudflared-linux-arm64":       "4dcab96c353485a9b7f3919c2762f2875560553469460c821a696b6f16e2d947",
	"cloudflared-windows-386.exe":   "017709a6d7e6bebb1e6691a0e856002a78ba1431531a31495ce85a04c69305b1",
	"cloudflared-windows-amd64.exe": "6957105acaf646bd45a85f651057bde93738a7124dc41d6324f8abfe530a7264",
}

func checkDigest(file, url string) error {
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("tunnel.checkDigest: %w", err)
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return fmt.Errorf("tunnel.checkDigest: %w", err)
	}
	if want := pinnedDigests[path.Base(url)]; want == "" || hex.EncodeToString(sum.Sum(nil)) != want {
		return fmt.Errorf("tunnel.checkDigest: %s is not the cloudflared %s this build expects", url, pinnedVersion)
	}
	return nil
}
