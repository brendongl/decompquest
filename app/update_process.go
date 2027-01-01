package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Set monotonically in releases together with updatePublicKey. Development
// builds deliberately cannot install updates without a configured signing key.
var updateSequence = "0"

type updateJob struct {
	Executable string   `json:"executable"`
	Candidate  string   `json:"candidate"`
	Envelope   []byte   `json:"envelope"`
	ParentPID  int      `json:"parentPID"`
	Args       []string `json:"args"`
	WindowOpen *bool    `json:"windowOpen,omitempty"`
	Nonce      string   `json:"nonce"`
}

// Windows login starts the server in the background. The user may have
// opened or closed its dashboard since then. Preserve all other flags,
// especially --no-window, and leave non-Windows and older jobs unchanged.
func (job updateJob) restartArgs() []string {
	if job.WindowOpen == nil {
		return job.Args
	}
	var args []string
	if !*job.WindowOpen {
		args = append(args, "--background")
	}
	for i := 0; i < len(job.Args); i++ {
		arg := job.Args[i]
		if !strings.HasPrefix(arg, "-") || arg == "--" || arg == "-" {
			return append(args, job.Args[i:]...)
		}
		name, _, inline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name == "background" {
			continue
		}
		args = append(args, arg)
		if !inline && (name == "data" || name == "listen" || name == "port") && i+1 < len(job.Args) {
			i++
			args = append(args, job.Args[i])
		}
	}
	return args
}

func currentUpdateSequence() uint64 { n, _ := strconv.ParseUint(updateSequence, 10, 64); return n }

// downloadUpdateEnvelope retains the exact signed envelope for independent
// verification by the helper; never trust a candidate path sent by a browser.
func downloadUpdateEnvelope(ctx context.Context) ([]byte, updateManifest, error) {
	key, err := base64.StdEncoding.DecodeString(updatePublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, updateManifest{}, errors.New("Automatic updates are not configured in this build. Your app and work are unchanged.")
	}
	return discoverUpdateEnvelope(ctx, updateHTTPClient(), key, currentUpdateSequence(), previewBuild == "true" || strings.Contains(version, "-"), time.Now())
}

func platformUpdateAsset(m updateManifest) (updateAsset, error) {
	for _, a := range m.Assets {
		if a.OS == runtime.GOOS && a.Arch == runtime.GOARCH {
			return a, nil
		}
	}
	return updateAsset{}, errors.New("This release does not include an update for your computer. Your app is unchanged.")
}

// prepareDesktopUpdate downloads and verifies first, then starts a copy of THIS
// executable as a helper. Caller must hold its start/pause gate from the first
// paused check until shutdown; this function must never be a remote-key route.
// The caller sends its successful HTTP response, then exits only after success.
func prepareDesktopUpdate(ctx context.Context, paused bool) error {
	if !paused {
		return errors.New("Pause your shift before installing an update.")
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return errors.New("Update this container using your Docker manager. Your work stays in its data volume.")
	}
	envelope, m, err := downloadUpdateEnvelope(ctx)
	if err != nil {
		return err
	}
	a, err := platformUpdateAsset(m)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(exe + ".previous"); !os.IsNotExist(err) {
		return errors.New("A previous app backup is still present. No update was started; keep that recovery copy safe.")
	}
	dir, err := os.MkdirTemp(filepath.Dir(exe), "decompquest-updater-")
	if err != nil {
		return errors.New("The app folder is not writable. Move DecompQuest to a folder you own before updating.")
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	candidate, err := stageUpdate(ctx, m, a, dir)
	if err != nil {
		return err
	}
	helper := filepath.Join(dir, "updater")
	if runtime.GOOS == "windows" {
		helper += ".exe"
	}
	src, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(helper, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dst, src)
	syncErr := dst.Sync()
	closeErr := dst.Close()
	if copyErr != nil {
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	job := updateJob{exe, candidate, envelope, os.Getpid(), os.Args[1:], updateWindowOpen(), hex.EncodeToString(nonce[:])}
	b, err := json.Marshal(job)
	if err != nil {
		return err
	}
	jobPath := filepath.Join(dir, "job.json")
	if err := os.WriteFile(jobPath, b, 0600); err != nil {
		return err
	}
	journalPath, err := writeUpdateRecoveryJournal(exe, envelope)
	if err != nil {
		return err
	}
	cmd := exec.Command(helper, "--decompquest-update-helper", jobPath)
	cmd.Env = cleanUpdateEnvironment(os.Environ())
	if err := cmd.Start(); err != nil {
		// This invocation exclusively created the journal; no transaction ran.
		_ = os.Remove(journalPath)
		return errors.New("The update helper could not start. Your app is unchanged.")
	}
	keep = true
	_ = cmd.Process.Release()
	return nil
}

func cleanUpdateEnvironment(env []string) []string {
	r := make([]string, 0, len(env))
	for _, e := range env {
		if !strings.HasPrefix(e, "DECOMPQUEST_UPDATE_") {
			r = append(r, e)
		}
	}
	return r
}

// updateBootstrap must be the first statement in main, before flag parsing or
// the already-running check. True means the helper handled this process.
func updateBootstrap() bool {
	if len(os.Args) < 2 || os.Args[1] != "--decompquest-update-helper" {
		return false
	}
	if len(os.Args) != 3 {
		return true
	}
	jobPath := os.Args[2]
	if err := runUpdateHelper(jobPath); err != nil {
		// A private, bounded receipt is inspectable next time the app opens. It
		// contains no original command-line arguments or user data.
		if dir, valid := validUpdateJobDirectory(jobPath); valid {
			_ = os.WriteFile(filepath.Join(dir, "result.txt"), []byte(err.Error()), 0600)
		}
	}
	return true
}

func validUpdateJobDirectory(jobPath string) (string, bool) {
	exe, err := os.Executable()
	if err != nil {
		return "", false
	}
	dir := filepath.Dir(exe)
	return dir, filepath.IsAbs(jobPath) && filepath.Clean(jobPath) == filepath.Join(dir, "job.json") && strings.HasPrefix(filepath.Base(dir), "decompquest-updater-")
}

func validateUpdateJob(job updateJob, dir string) error {
	if !filepath.IsAbs(job.Executable) || filepath.Clean(job.Executable) != job.Executable || filepath.Dir(job.Executable) != filepath.Dir(dir) {
		return errors.New("The update target is outside the app folder.")
	}
	rel, err := filepath.Rel(dir, job.Candidate)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." || filepath.IsAbs(rel) {
		return errors.New("The update candidate is outside its staging folder.")
	}
	real, err := filepath.EvalSymlinks(job.Candidate)
	if err != nil || real != filepath.Clean(job.Candidate) {
		return errors.New("The staged update path changed.")
	}
	if job.ParentPID <= 0 || job.ParentPID == os.Getpid() || len(job.Nonce) != 64 {
		return errors.New("The update startup handshake is invalid.")
	}
	if _, err := hex.DecodeString(job.Nonce); err != nil {
		return errors.New("The update startup handshake is invalid.")
	}
	for _, arg := range job.Args {
		if strings.HasPrefix(arg, "--decompquest-update-helper") {
			return errors.New("Nested update helpers are not allowed.")
		}
	}
	return nil
}

func runUpdateHelper(jobPath string) error {
	dir, valid := validUpdateJobDirectory(jobPath)
	if !valid {
		return errors.New("The updater job location is invalid.")
	}
	f, err := os.Open(jobPath)
	if err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(f, 512<<10))
	f.Close()
	if err != nil {
		return err
	}
	var job updateJob
	if err := json.Unmarshal(b, &job); err != nil {
		return err
	}
	if err := validateUpdateJob(job, dir); err != nil {
		return err
	}
	job.Args = job.restartArgs() // shared by the new version and a verified rollback
	key, err := base64.StdEncoding.DecodeString(updatePublicKey)
	if err != nil {
		return err
	}
	m, err := verifyUpdateManifest(job.Envelope, key, currentUpdateSequence(), time.Now())
	if err != nil {
		return err
	}
	a, err := platformUpdateAsset(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := waitUpdateParent(ctx, job.ParentPID); err != nil {
		return errors.New("The old app did not close in time. Nothing was installed.")
	}
	readyPath := filepath.Join(dir, "ready")
	originalHash, err := hashRecoveryFile(job.Executable)
	if err != nil {
		return err
	}
	err = replaceUpdate(job.Executable, job.Candidate, a, true, func() error {
		return startUpdatedApp(job, m, readyPath, 45*time.Second)
	})
	if err != nil {
		// Use the digest captured by THIS helper, never an unsigned journal hash.
		if archiveRestoredUpdate(job, originalHash) == nil {
			cmd := exec.Command(job.Executable, job.Args...)
			cmd.Env = cleanUpdateEnvironment(os.Environ())
			if cmd.Start() == nil {
				_ = cmd.Process.Release()
			}
		}
		return err
	}
	_ = os.WriteFile(filepath.Join(dir, "result.txt"), []byte("Update installed and startup confirmed."), 0600)
	// Independently check the running release bytes, then preserve the backup
	// and journal together. A failed cleanup does not roll back a healthy app;
	// the next ordinary startup will retry or explain manual recovery.
	if _, cleanupErr := recoverUpdateFiles(job.Executable, key, m.Sequence, m.Version); cleanupErr != nil {
		_ = os.WriteFile(filepath.Join(dir, "result.txt"), []byte("Update started successfully. "+cleanupErr.Error()), 0600)
	}
	return nil
}

// archiveRestoredUpdate permits restart only when the current file is exactly
// the original observed before replacement and no unresolved backup remains.
func archiveRestoredUpdate(job updateJob, originalHash string) error {
	current, err := hashRecoveryFile(job.Executable)
	if err != nil || originalHash == "" || current != originalHash {
		return errors.New("The original app was not safely restored; manual recovery is required.")
	}
	if _, err := os.Lstat(job.Executable + ".previous"); !os.IsNotExist(err) {
		return errors.New("An unresolved update backup remains.")
	}
	path := updateJournalPath(job.Executable)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 512<<10 {
		return errors.New("The update recovery record cannot be safely archived.")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(f, (512<<10)+1))
	f.Close()
	var journal updateRecoveryJournal
	if err != nil || len(b) > 512<<10 || json.Unmarshal(b, &journal) != nil || !bytes.Equal(journal.Envelope, job.Envelope) || journal.OriginalSHA256 != originalHash {
		return errors.New("The update recovery record changed; manual recovery is required.")
	}
	dir, err := os.MkdirTemp(filepath.Dir(job.Executable), "decompquest-recovery-")
	if err != nil {
		return err
	}
	if err := os.Rename(path, filepath.Join(dir, "update-journal.json")); err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(dir, "result.txt"), []byte("Update failed; the original app was restored and its bytes verified before restart."), 0600)
	return nil
}

func startUpdatedApp(job updateJob, m updateManifest, readyPath string, timeout time.Duration) error {
	// Reject stale handshakes before launching: this receipt belongs to one
	// attempt only and a replay must not make a failed startup look healthy.
	if _, err := os.Lstat(readyPath); !os.IsNotExist(err) {
		return errors.New("A startup receipt already exists; refusing to reuse it.")
	}
	cmd := exec.Command(job.Executable, job.Args...)
	cmd.Env = append(cleanUpdateEnvironment(os.Environ()), "DECOMPQUEST_UPDATE_READY="+readyPath, "DECOMPQUEST_UPDATE_NONCE="+job.Nonce, "DECOMPQUEST_UPDATE_VERSION="+m.Version)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return errors.New("The updated app exited before startup finished.")
		case <-timer.C:
			_ = cmd.Process.Kill()
			<-done
			return errors.New("The updated app did not confirm startup in time.")
		case <-ticker.C:
			info, err := os.Lstat(readyPath)
			if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(job.Nonce)) {
				continue
			}
			b, err := os.ReadFile(readyPath)
			if err == nil && string(b) == job.Nonce {
				return nil
			}
		}
	}
}

// confirmUpdateStartup is called AFTER listening, configuration load and HTTP
// server startup. An unrelated running app cannot satisfy this private nonce.
func confirmUpdateStartup() error {
	path := os.Getenv("DECOMPQUEST_UPDATE_READY")
	if path == "" {
		return nil
	}
	nonce := os.Getenv("DECOMPQUEST_UPDATE_NONCE")
	expected := os.Getenv("DECOMPQUEST_UPDATE_VERSION")
	if len(nonce) != 64 || strings.TrimPrefix(version, "v") != strings.TrimPrefix(expected, "v") {
		return errors.New("The update startup version does not match the signed release.")
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if !filepath.IsAbs(path) || filepath.Base(path) != "ready" || !strings.HasPrefix(filepath.Base(dir), "decompquest-updater-") || filepath.Dir(dir) != filepath.Dir(exe) {
		return errors.New("Invalid update handshake location.")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(nonce)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
