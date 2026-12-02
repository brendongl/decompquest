package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"github.com/sparecycles/sparecycles/internal/releasemeta"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func signingFixture(t *testing.T) (string, string, ed25519.PrivateKey) {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module fixture"), 0600)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(root, "test-key.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	return repo, keyPath, key
}
func TestPrivateKeyNeverInsideRepository(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("production signing is restricted to Unix permission checks")
	}
	repo, keyPath, _ := signingFixture(t)
	if _, err := readSigningKey(keyPath, repo); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(keyPath)
	inside := filepath.Join(repo, "private.pem")
	os.WriteFile(inside, b, 0600)
	if _, err := readSigningKey(inside, repo); err == nil {
		t.Fatal("repository key accepted")
	}
	if runtime.GOOS != "windows" {
		os.Chmod(keyPath, 0644)
		if _, err := readSigningKey(keyPath, repo); err == nil {
			t.Fatal("world readable key accepted")
		}
	}
}

func TestManifestHashesVerifiedSnapshotDespiteReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app")
	original := []byte("verified executable")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	verify := func(snapshot []byte, _, _ string) error {
		if string(snapshot) != string(original) {
			t.Fatal("wrong verification bytes")
		}
		// Replace with different bytes of the exact same size during verification.
		replacement := []byte(strings.Repeat("x", len(original)))
		return os.WriteFile(path, replacement, 0600)
	}
	m, err := makeManifest("v1", 1, time.Now().Add(time.Hour), []string{"linux/amd64=" + path}, verify)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(original)
	if m.Assets[0].SHA256 != hex.EncodeToString(want[:]) {
		t.Fatal("signed unverified replacement")
	}
}
func TestManifestDeterministicAndSigned(t *testing.T) {
	_, _, key := signingFixture(t)
	root := t.TempDir()
	a := filepath.Join(root, "linux-app")
	b := filepath.Join(root, "windows-app.exe")
	os.WriteFile(a, []byte("linux"), 0600)
	os.WriteFile(b, []byte("windows"), 0600)
	expires := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	verify := func([]byte, string, string) error { return nil }
	m1, err := makeManifest("v1.0.0", 3, expires, []string{"windows/amd64=" + b, "linux/amd64=" + a}, verify)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := makeManifest("v1.0.0", 3, expires, []string{"linux/amd64=" + a, "windows/amd64=" + b}, verify)
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := signManifest(m1, key)
	b2, _ := signManifest(m2, key)
	if string(b1) != string(b2) {
		t.Fatal("asset ordering changes output")
	}
	var env envelope
	if err := json.Unmarshal(b1, &env); err != nil {
		t.Fatal(err)
	}
	payload, _ := base64.StdEncoding.DecodeString(env.Payload)
	sig, _ := base64.StdEncoding.DecodeString(env.Signature)
	if !ed25519.Verify(key.Public().(ed25519.PublicKey), payload, sig) {
		t.Fatal("invalid signature")
	}
	payload[0] ^= 1
	if ed25519.Verify(key.Public().(ed25519.PublicKey), payload, sig) {
		t.Fatal("tampered payload accepted")
	}
}
func TestRejectAssetSymlinkAndDuplicate(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "app")
	os.WriteFile(path, []byte("a"), 0600)
	verify := func([]byte, string, string) error { return nil }
	if _, err := makeManifest("v1.0.0", 1, time.Now(), []string{"linux/amd64=" + path, "linux/amd64=" + path}, verify); err == nil {
		t.Fatal("duplicate accepted")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(path, link); err == nil {
		if _, err := makeManifest("v1.0.0", 1, time.Now(), []string{"linux/amd64=" + link}, verify); err == nil {
			t.Fatal("symlink accepted")
		}
	}
}
func TestSignActualGoBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("production signing is restricted to Unix permission checks")
	}
	repo, keyPath, key := signingFixture(t)
	root := t.TempDir()
	src := filepath.Join(repo, "main.go")
	appBinary := filepath.Join(root, "DecompQuest-test")
	if runtime.GOOS == "windows" {
		appBinary += ".exe"
	}
	code := "package main\nimport \"fmt\"\nvar updatePublicKey,updateSequence,version string\nfunc main(){fmt.Println(updatePublicKey,updateSequence,version)}\n"
	os.WriteFile(src, []byte(code), 0600)
	pub := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	for _, args := range [][]string{{"init"}, {"add", "."}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git fixture: %s %v", out, err)
		}
	}
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=true", "-ldflags", "-X main.updatePublicKey="+pub+" -X main.updateSequence=3 -X main.version=1.0.0", "-o", appBinary, ".")
	cmd.Dir = repo
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v %s", err, output)
	}
	if err := verifyBuild(appBinary, runtime.GOOS, runtime.GOARCH, "v1.0.0", 3, pub); err == nil {
		t.Fatal("missing trailer accepted")
	}
	c := exec.Command("git", "rev-parse", "HEAD")
	c.Dir = repo
	revision, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(appBinary)
	digest := sha256.Sum256(raw)
	meta, _ := json.Marshal(releasemeta.Metadata{Schema: 1, RawSHA256: hex.EncodeToString(digest[:]), PublicKey: pub, Sequence: 3, Version: "1.0.0", OS: runtime.GOOS, Arch: runtime.GOARCH, VCSRevision: strings.TrimSpace(string(revision))})
	frame := make([]byte, 4)
	binary.BigEndian.PutUint32(frame, uint32(len(meta)))
	wrapped := append(append(append(raw, meta...), frame...), []byte(releasemeta.Footer)...)
	if err := os.WriteFile(appBinary, wrapped, 0700); err != nil {
		t.Fatal(err)
	}
	if err := verifyBuild(appBinary, runtime.GOOS, runtime.GOARCH, "v1.0.0", 3, pub); err != nil {
		t.Fatal(err)
	}
	mixed := []byte(strings.Replace(string(meta), `"schema":`, `"Schema":`, 1))
	mixedFrame := make([]byte, 4)
	binary.BigEndian.PutUint32(mixedFrame, uint32(len(mixed)))
	mixedBinary := append(append(append(append([]byte{}, raw...), mixed...), mixedFrame...), []byte(releasemeta.Footer)...)
	if _, err := releasemeta.ReadBytes(mixedBinary); err == nil {
		t.Fatal("mixed-case field accepted")
	}
	if err := verifyBuild(appBinary, runtime.GOOS, runtime.GOARCH, "v1.0.0", 4, pub); err == nil {
		t.Fatal("wrong sequence accepted")
	}
	out := filepath.Join(root, "update-manifest.json")
	args := []string{"--key", keyPath, "--repo-root", repo, "--version", "v1.0.0", "--sequence", "3", "--expires", time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "--asset", runtime.GOOS + "/" + runtime.GOARCH + "=" + appBinary, "--out", out}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err == nil {
		t.Fatal("existing manifest overwritten")
	}
	wrapped[100] ^= 1
	os.WriteFile(appBinary, wrapped, 0700)
	if err := verifyBuild(appBinary, runtime.GOOS, runtime.GOARCH, "v1.0.0", 3, pub); err == nil {
		t.Fatal("raw tampering accepted")
	}
}
