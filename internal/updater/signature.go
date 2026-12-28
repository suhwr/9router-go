package updater

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ReleasePublicKey is the base64 Ed25519 key that signs releases. Release
// builds set it with -ldflags; UPDATE_PUBLIC_KEY overrides it. The private half
// lives outside the release page, so replacing the files there is not enough.
var ReleasePublicKey = ""

const signatureSuffix = ".sig"

var errNoReleaseKey = errors.New("no release signing key is configured")

func releasePublicKey() (ed25519.PublicKey, error) {
	encoded := strings.TrimSpace(os.Getenv("UPDATE_PUBLIC_KEY"))
	if encoded == "" {
		encoded = strings.TrimSpace(ReleasePublicKey)
	}
	if encoded == "" {
		return nil, errNoReleaseKey
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("the release signing key is not a base64 Ed25519 public key")
	}
	return key, nil
}

// UnattendedUpdatesAllowed reports whether an update may be installed with
// nobody watching: only when a signature can prove who built it.
func UnattendedUpdatesAllowed() bool {
	_, err := releasePublicKey()
	return err == nil
}

// releaseMessage is what scripts/sign-release.sh signs. The version is part of
// it so an old signed build cannot be offered as a new one.
func releaseMessage(version, file, sha256 string) []byte {
	return []byte("9router-go release\n" + strings.TrimPrefix(version, "v") + "\n" + file + "\n" + strings.ToLower(sha256) + "\n")
}

// InstallUpdate checks the release signature when this build knows the signing
// key, then verifies the checksum and replaces the binary.
func InstallUpdate(ctx context.Context, info *UpdateInfo) error {
	key, err := releasePublicKey()
	if errors.Is(err, errNoReleaseKey) {
		return PerformSelfUpdate(info.DownloadURL, info.SHA256)
	}
	if err != nil {
		return err
	}
	signature, err := fetchSignature(ctx, info.DownloadURL+signatureSuffix)
	if err != nil {
		return fmt.Errorf("release signature: %w", err)
	}
	if !ed25519.Verify(key, releaseMessage(info.LatestVersion, assetFileName(info.DownloadURL), info.SHA256), signature) {
		return fmt.Errorf("refusing to install %s: the release signature does not match", info.LatestVersion)
	}
	return PerformSelfUpdate(info.DownloadURL, info.SHA256)
}

func fetchSignature(ctx context.Context, url string) ([]byte, error) {
	if !isAllowedUpdateURL(url) {
		return nil, fmt.Errorf("insecure address %s", url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(strings.TrimSpace(string(body)))
}
