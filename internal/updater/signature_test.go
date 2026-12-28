package updater

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// An install script and a self-update that name different owners means the
// second one replaces this build with somebody else's.
func TestUpdatesComeFromTheRepositoryThatWasInstalled(t *testing.T) {
	script, err := os.ReadFile("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^REPO="\$\{REPO:-([^}]+)\}"`).FindSubmatch(script)
	if m == nil {
		t.Fatal("install.sh names no repository")
	}
	if installed := string(m[1]); DefaultGitHubRepo != installed || !strings.Contains(DefaultUpdateURL, "/"+installed+"/") {
		t.Errorf("install.sh uses %s, updates come from %s and %s", installed, DefaultGitHubRepo, DefaultUpdateURL)
	}
}

type fakeRelease struct {
	info *UpdateInfo
	exe  string
	sig  string
}

func newFakeRelease(t *testing.T) *fakeRelease {
	t.Helper()
	binary := append([]byte("\x7fELF"), make([]byte, 2048)...)
	f := &fakeRelease{exe: filepath.Join(t.TempDir(), "9router-go")}
	if err := os.WriteFile(f.exe, []byte("running version"), 0o700); err != nil {
		t.Fatal(err)
	}
	previous := selfExecutable
	selfExecutable = func() (string, error) { return f.exe, nil }
	t.Cleanup(func() { selfExecutable = previous })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/9router-go-linux-amd64":
			w.Write(binary)
		case r.URL.Path == "/9router-go-linux-amd64.sig" && f.sig != "":
			w.Write([]byte(f.sig + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	f.info = &UpdateInfo{LatestVersion: "2.0.0", HasUpdate: true, DownloadURL: srv.URL + "/9router-go-linux-amd64", SHA256: ComputeSHA256(binary)}
	return f
}

func (f *fakeRelease) replaced(t *testing.T) bool {
	t.Helper()
	got, err := os.ReadFile(f.exe)
	if err != nil {
		t.Fatal(err)
	}
	return string(got) != "running version"
}

// The checksum sits next to the binary, so whoever can replace one can replace
// both. Only a signature made elsewhere proves who built it.
func TestSignedChannelRefusesAnythingNotSignedForThisVersion(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, stranger, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("UPDATE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(public))
	sign := func(key ed25519.PrivateKey, version, sha string) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(key, releaseMessage(version, "9router-go-linux-amd64", sha)))
	}
	f := newFakeRelease(t)
	for name, sig := range map[string]string{
		"missing":                 "",
		"garbage":                 "bm90IGEgc2lnbmF0dXJl",
		"another key":             sign(stranger, "2.0.0", f.info.SHA256),
		"an older signed release": sign(private, "1.0.0", f.info.SHA256),
		"another file":            sign(private, "2.0.0", strings.Repeat("0", 64)),
	} {
		f.sig = sig
		if err := InstallUpdate(t.Context(), f.info); err == nil || f.replaced(t) {
			t.Fatalf("%s: the update was installed (%v)", name, err)
		}
	}
	f.sig = sign(private, "2.0.0", f.info.SHA256)
	if err := InstallUpdate(t.Context(), f.info); err != nil || !f.replaced(t) {
		t.Errorf("a properly signed update was refused: %v", err)
	}
}

func TestADamagedReleaseKeyIsNotTreatedAsNoKey(t *testing.T) {
	t.Setenv("UPDATE_PUBLIC_KEY", "too-short")
	f := newFakeRelease(t)
	if err := InstallUpdate(t.Context(), f.info); err == nil || f.replaced(t) {
		t.Errorf("installed without checking the signature: %v", err)
	}
	if UnattendedUpdatesAllowed() {
		t.Error("unattended updates run with an unusable key")
	}
}

func TestUnattendedUpdatesNeedASignedChannel(t *testing.T) {
	t.Setenv("UPDATE_PUBLIC_KEY", "")
	if UnattendedUpdatesAllowed() {
		t.Error("without a release key nobody vouches for the file, and nobody is watching")
	}
}

// The script signs with openssl, the gateway verifies with Go: they have to
// agree on every byte of the message.
func TestReleaseScriptSignaturesAreAccepted(t *testing.T) {
	for _, tool := range []string{"bash", "openssl", "base64"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	digest := strings.Repeat("ab", 32)
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS.txt"), []byte(digest+"  9router-go-linux-amd64\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "../../scripts/sign-release.sh", "v2.0.0", filepath.Join(dir, "SHA256SUMS.txt"))
	cmd.Env = append(os.Environ(), "RELEASE_SIGNING_KEY="+string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	encoded, err := os.ReadFile(filepath.Join(dir, "9router-go-linux-amd64.sig"))
	if err != nil {
		t.Fatal(err)
	}
	signature, err := base64.StdEncoding.DecodeString(string(encoded))
	if err != nil || !ed25519.Verify(public, releaseMessage("2.0.0", "9router-go-linux-amd64", digest), signature) {
		t.Errorf("the gateway rejects what the release script signed: %v", err)
	}
}
