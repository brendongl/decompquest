package main

// Updates are opt-in installs, not a remote execution channel. Release metadata
// is signed separately from GitHub, and an unavailable signing key fails closed.
import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Inject the public key (never a private key) and release sequence at build time.
var updatePublicKey = ""

const maxUpdateBytes int64 = 128 << 20

var errNoNewerUpdate = errors.New("No newer signed update was found for this release channel. Your app is unchanged.")

type updateAsset struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type updateManifest struct {
	Version  string        `json:"version"`
	Sequence uint64        `json:"sequence"`
	Expires  time.Time     `json:"expires"`
	Assets   []updateAsset `json:"assets"`
}
type signedUpdate struct {
	// The signature covers these exact decoded bytes, not re-serialized JSON.
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

var updateVersionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`)

func verifyUpdateManifest(raw []byte, key ed25519.PublicKey, currentSequence uint64, now time.Time) (updateManifest, error) {
	var m updateManifest
	if len(key) != ed25519.PublicKeySize {
		return m, errors.New("Automatic updates are not configured in this build. Your installed app and work are unchanged.")
	}
	if len(raw) > 256<<10 {
		return m, errors.New("The update description is too large; nothing was installed.")
	}
	var env signedUpdate
	if err := json.Unmarshal(raw, &env); err != nil {
		return m, errors.New("The update description could not be read; nothing was installed.")
	}
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return m, errors.New("The update description is damaged; nothing was installed.")
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil || !ed25519.Verify(key, payload, sig) {
		return m, errors.New("The update signature is not trusted. Nothing was downloaded or installed.")
	}
	if err := json.Unmarshal(payload, &m); err != nil {
		return m, errors.New("The signed update description is invalid.")
	}
	if !updateVersionPattern.MatchString(m.Version) || m.Sequence == 0 {
		return m, errors.New("This update has an invalid version or release sequence. Your app is unchanged.")
	}
	if len(m.Assets) == 0 || len(m.Assets) > 12 {
		return m, errors.New("The update has no usable download list.")
	}
	seen := map[string]bool{}
	for _, a := range m.Assets {
		digest, err := hex.DecodeString(a.SHA256)
		id := a.OS + "/" + a.Arch
		if err != nil || len(digest) != sha256.Size || a.Size <= 0 || a.Size > maxUpdateBytes || seen[id] || !officialUpdateAssetURL(a.URL, m.Version) {
			return m, errors.New("The update contains an unsafe or invalid download. Nothing was installed.")
		}
		if (a.OS != "windows" && a.OS != "linux" && a.OS != "darwin") || (a.Arch != "amd64" && a.Arch != "arm64") {
			return m, errors.New("The update has an unsupported platform entry.")
		}
		seen[id] = true
	}
	// A valid signed current/older release is never installable. Its expiry is
	// irrelevant because no installation will occur; do not call it a bad update.
	if m.Sequence <= currentSequence {
		return m, errNoNewerUpdate
	}
	if !m.Expires.After(now) {
		return m, errors.New("This update has expired. Your app is unchanged; wait for a freshly signed release.")
	}
	return m, nil
}

func officialUpdateAssetURL(raw, version string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return false
	}
	prefix := "/brendongl/decompquest/releases/download/" + version + "/"
	if !strings.HasPrefix(u.Path, prefix) {
		return false
	}
	name := strings.TrimPrefix(u.Path, prefix)
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\")
}

func updateHTTPClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil {
			return errors.New("unsafe update redirect")
		}
		switch req.URL.Host {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
		return errors.New("update redirect left the official download service")
	}}
}

func fetchUpdateManifest(ctx context.Context, currentSequence uint64) (updateManifest, error) {
	key, err := base64.StdEncoding.DecodeString(updatePublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return updateManifest{}, errors.New("Automatic updates are not configured in this build. Your installed app and work are unchanged.")
	}
	_, m, err := discoverUpdateEnvelope(ctx, updateHTTPClient(), key, currentSequence, previewBuild == "true" || strings.Contains(version, "-"), time.Now())
	return m, err
}

// stageUpdate must receive an asset from verifyUpdateManifest, never request JSON.
// It checks the destination bytes again; callers must also check at install time.
func stageUpdate(ctx context.Context, m updateManifest, a updateAsset, parent string) (string, error) {
	if !officialUpdateAssetURL(a.URL, m.Version) || a.Size <= 0 || a.Size > maxUpdateBytes {
		return "", errors.New("Invalid update download.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return "", err
	}
	resp, err := updateHTTPClient().Do(req)
	if err != nil {
		return "", errors.New("The update download was interrupted. Your app is unchanged.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("The update download failed (server status %d).", resp.StatusCode)
	}
	return stageUpdateReader(ctx, resp.Body, a, parent)
}

func stageUpdateReader(ctx context.Context, r io.Reader, a updateAsset, parent string) (result string, err error) {
	if a.Size <= 0 || a.Size > maxUpdateBytes {
		return "", errors.New("Invalid update size.")
	}
	dir, err := os.MkdirTemp(parent, "decompquest-update-")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	path := filepath.Join(dir, "candidate")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(&updateContextReader{ctx, r}, a.Size+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		return "", errors.New("The update could not be saved completely. Your app is unchanged.")
	}
	if n != a.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256) {
		return "", errors.New("The downloaded update did not match its signed checksum. It was discarded; your app is unchanged.")
	}
	return path, nil
}

type updateContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *updateContextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

// replaceUpdate is called by a separate updater process only AFTER the old app
// has exited. startAndConfirm must start the new app and confirm its signed
// version via a private startup handshake, not just observe an open TCP port.
// The old executable is retained for recovery. No user data is touched.
func replaceUpdate(executable, candidate string, a updateAsset, paused bool, startAndConfirm func() error) error {
	if !paused {
		return errors.New("Pause your shift before installing an update. No files were changed.")
	}
	if startAndConfirm == nil {
		return errors.New("The startup safety check is unavailable. No files were changed.")
	}
	info, err := os.Lstat(executable)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("The installed app is not a regular file. No files were changed.")
	}
	ci, err := os.Lstat(candidate)
	if err != nil || !ci.Mode().IsRegular() || ci.Size() != a.Size {
		return errors.New("The staged update is missing or changed. No files were changed.")
	}
	f, err := os.Open(candidate)
	if err != nil {
		return err
	}
	defer f.Close()
	// Copy into the executable directory: atomic renames cannot cross volumes.
	staged, err := stageUpdateReader(context.Background(), f, a, filepath.Dir(executable))
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(staged))
	if err = os.Chmod(staged, info.Mode().Perm()); err != nil {
		return err
	}
	backup := executable + ".previous"
	if _, err := os.Lstat(backup); !os.IsNotExist(err) {
		return errors.New("A previous update backup already exists. Keep it safe before installing another update.")
	}
	// Copy the backup before replacing, rather than renaming the original
	// away: an interrupted transaction must not leave the app path missing.
	old, err := os.Open(executable)
	if err != nil {
		return err
	}
	bf, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		old.Close()
		return err
	}
	_, copyErr := io.Copy(bf, old)
	old.Close()
	syncErr := bf.Sync()
	closeErr := bf.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(backup)
		return errors.New("The recovery backup could not be saved. No update was installed.")
	}
	rollback := func(cause error) error {
		// The startup callback must stop a failed new process before returning.
		if e := renameRetry(backup, executable); e != nil {
			return fmt.Errorf("Update failed; the old app is safe in its .previous backup, but automatic recovery failed: %w", e)
		}
		return fmt.Errorf("The update did not start correctly. The previous app was restored: %w", cause)
	}
	if err = renameRetry(staged, executable); err != nil {
		return rollback(err)
	}
	if err = startAndConfirm(); err != nil {
		return rollback(err)
	}
	return nil
}
