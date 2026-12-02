package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
func TestManifestDeterministicAndSigned(t *testing.T) {
	_, _, key := signingFixture(t)
	root := t.TempDir()
	a := filepath.Join(root, "linux-app")
	b := filepath.Join(root, "windows-app.exe")
	os.WriteFile(a, []byte("linux"), 0600)
	os.WriteFile(b, []byte("windows"), 0600)
	expires := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	verify := func(string, string, string) error { return nil }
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
	verify := func(string, string, string) error { return nil }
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
	src := filepath.Join(root, "main.go")
	binary := filepath.Join(root, "DecompQuest-test")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	code := "package main\nimport \"fmt\"\nvar updatePublicKey,updateSequence,version string\nfunc main(){fmt.Println(updatePublicKey,updateSequence,version)}\n"
	os.WriteFile(src, []byte(code), 0600)
	pub := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	cmd := exec.Command("go", "build", "-buildvcs=false", "-ldflags", "-X main.updatePublicKey="+pub+" -X main.updateSequence=3 -X main.version=1.0.0", "-o", binary, src)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v %s", err, output)
	}
	if err := verifyBuild(binary, runtime.GOOS, runtime.GOARCH, "v1.0.0", 3, pub); err != nil {
		t.Fatal(err)
	}
	if err := verifyBuild(binary, runtime.GOOS, runtime.GOARCH, "v1.0.0", 4, pub); err == nil {
		t.Fatal("wrong sequence accepted")
	}
	out := filepath.Join(root, "update-manifest.json")
	args := []string{"--key", keyPath, "--repo-root", repo, "--version", "v1.0.0", "--sequence", "3", "--expires", time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "--asset", runtime.GOOS + "/" + runtime.GOARCH + "=" + binary, "--out", out}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err == nil {
		t.Fatal("existing manifest overwritten")
	}
}
