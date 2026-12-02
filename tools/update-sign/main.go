// update-sign signs reviewed release binaries locally. It never generates keys,
// uploads assets, edits releases, or reads a key from inside the repository.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type asset struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type manifest struct {
	Version  string    `json:"version"`
	Sequence uint64    `json:"sequence"`
	Expires  time.Time `json:"expires"`
	Assets   []asset   `json:"assets"`
}
type envelope struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}
type assetsFlag []string

func (a *assetsFlag) String() string     { return strings.Join(*a, ",") }
func (a *assetsFlag) Set(s string) error { *a = append(*a, s); return nil }

var versionRE = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`)
var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Update signing stopped:", err)
		os.Exit(1)
	}
}
func run(args []string) error {
	fs := flag.NewFlagSet("update-sign", flag.ContinueOnError)
	keyPath := fs.String("key", "", "external Ed25519 PKCS#8 PEM private-key file (0600)")
	repo := fs.String("repo-root", ".", "repository root; keys inside it are refused")
	version := fs.String("version", "", "exact GitHub release tag, including v")
	sequence := fs.Uint64("sequence", 0, "strictly increasing release sequence compiled into every binary")
	expires := fs.String("expires", "", "explicit manifest expiry in RFC3339 UTC")
	out := fs.String("out", "update-manifest.json", "new envelope output file; never overwrites")
	var inputs assetsFlag
	fs.Var(&inputs, "asset", "repeat OS/ARCH=PATH for each reviewed raw binary")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if !versionRE.MatchString(*version) || *sequence == 0 {
		return errors.New("provide a valid v-prefixed release tag and positive sequence")
	}
	exp, err := time.Parse(time.RFC3339, *expires)
	if err != nil || !exp.After(time.Now()) {
		return errors.New("provide an explicit future RFC3339 expiry")
	}
	if len(inputs) == 0 || len(inputs) > 12 {
		return errors.New("provide between one and twelve platform binaries")
	}
	key, err := readSigningKey(*keyPath, *repo)
	if err != nil {
		return err
	}
	pub := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	m, err := makeManifest(*version, *sequence, exp.UTC(), inputs, func(path, goos, arch string) error { return verifyBuild(path, goos, arch, *version, *sequence, pub) })
	if err != nil {
		return err
	}
	raw, err := signManifest(m, key)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return fmt.Errorf("create a new output file: %w", err)
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	fmt.Printf("Signed %d verified binaries for %s (sequence %d). No files were uploaded.\nPublic key: %s\n", len(m.Assets), m.Version, m.Sequence, pub)
	return nil
}

func readSigningKey(path, repo string) (ed25519.PrivateKey, error) {
	if runtime.GOOS == "windows" {
		return nil, errors.New("run the signing tool on Linux or macOS; Windows private-key ACL verification is not implemented")
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("the signing key must use an absolute path outside the repository")
	}
	root, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return nil, errors.New("repo-root must identify this Go repository")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, errors.New("cannot open the external signing key")
	}
	rel, err := filepath.Rel(root, real)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return nil, errors.New("never store a private signing key in the repository")
	}
	info, err := os.Lstat(real)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("signing key must be a private regular file, at most 16KiB, with no group/other permissions")
	}
	b, err := os.ReadFile(real)
	if err != nil {
		return nil, errors.New("cannot read the external signing key")
	}
	block, rest := pem.Decode(b)
	if block == nil || block.Type != "PRIVATE KEY" || len(strings.TrimSpace(string(rest))) != 0 {
		return nil, errors.New("key must contain exactly one unencrypted PKCS#8 PRIVATE KEY PEM block")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid PKCS#8 signing key")
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("only Ed25519 signing keys are supported")
	}
	return key, nil
}

func makeManifest(version string, sequence uint64, expires time.Time, inputs []string, verify func(string, string, string) error) (manifest, error) {
	m := manifest{Version: version, Sequence: sequence, Expires: expires}
	seen := map[string]bool{}
	names := map[string]bool{}
	for _, input := range inputs {
		platform, path, ok := strings.Cut(input, "=")
		if !ok {
			return m, errors.New("asset must be OS/ARCH=PATH")
		}
		goos, arch, ok := strings.Cut(platform, "/")
		if !ok || (goos != "windows" && goos != "linux" && goos != "darwin") || (arch != "amd64" && arch != "arm64") || seen[platform] {
			return m, errors.New("unsupported or duplicate asset platform")
		}
		seen[platform] = true
		name := filepath.Base(path)
		if !nameRE.MatchString(name) {
			return m, errors.New("asset filenames must contain only letters, digits, dots, hyphens and underscores")
		}
		if names[name] {
			return m, errors.New("each release asset needs a unique filename")
		}
		names[name] = true
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 128<<20 {
			return m, errors.New("asset must be a regular raw binary between one byte and 128MiB")
		}
		if err := verify(path, goos, arch); err != nil {
			return m, err
		}
		f, err := os.Open(path)
		if err != nil {
			return m, err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, (128<<20)+1))
		f.Close()
		if err != nil || n != info.Size() {
			return m, errors.New("asset changed while it was being signed; rebuild and retry")
		}
		m.Assets = append(m.Assets, asset{goos, arch, "https://github.com/brendongl/decompquest/releases/download/" + version + "/" + name, hex.EncodeToString(h.Sum(nil)), n})
	}
	sort.Slice(m.Assets, func(i, j int) bool { return m.Assets[i].OS+"/"+m.Assets[i].Arch < m.Assets[j].OS+"/"+m.Assets[j].Arch })
	return m, nil
}
func verifyBuild(path, goos, arch, version string, sequence uint64, publicKey string) error {
	b, err := buildinfo.ReadFile(path)
	if err != nil {
		return errors.New("asset is not a readable Go executable")
	}
	s := map[string]string{}
	for _, v := range b.Settings {
		s[v.Key] = v.Value
	}
	if s["GOOS"] != goos || s["GOARCH"] != arch || s["vcs.modified"] == "true" {
		return errors.New("asset platform differs from its label, or it was built from a dirty checkout")
	}
	flags := strings.Fields(s["-ldflags"])
	for _, want := range []string{"main.updatePublicKey=" + publicKey, "main.updateSequence=" + strconv.FormatUint(sequence, 10)} {
		found := false
		for i, word := range flags {
			if word == want && i > 0 && flags[i-1] == "-X" {
				found = true
			}
		}
		if !found {
			return errors.New("binary lacks the expected compiled OTA public key or release sequence")
		}
	}
	want := "main.version=" + strings.TrimPrefix(version, "v")
	found := false
	for i, word := range flags {
		if word == want && i > 0 && flags[i-1] == "-X" {
			found = true
		}
	}
	if !found {
		return errors.New("binary version does not match the release tag")
	}
	return nil
}
func signManifest(m manifest, key ed25519.PrivateKey) ([]byte, error) {
	payload, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(key, payload)
	return json.Marshal(envelope{base64.StdEncoding.EncodeToString(payload), base64.StdEncoding.EncodeToString(sig)})
}
