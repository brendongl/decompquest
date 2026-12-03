package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type updateRecoveryJournal struct {
	Envelope []byte `json:"envelope"`
	// Informational only: unsigned local hashes never authorize restoration.
	OriginalSHA256 string `json:"originalSHA256"`
}

func updateJournalPath(executable string) string { return executable + ".update-journal.json" }

func hashRecoveryFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxUpdateBytes {
		return "", errors.New("The recovery file is missing, linked, or outside the size limit.")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxUpdateBytes+1))
	if err != nil || n != info.Size() {
		return "", errors.New("The recovery file changed while it was checked.")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeUpdateRecoveryJournal(executable string, envelope []byte) (string, error) {
	if len(envelope) > 256<<10 {
		return "", errors.New("The update recovery description exceeds its safety limit.")
	}
	hash, err := hashRecoveryFile(executable)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(updateRecoveryJournal{envelope, hash})
	if err != nil {
		return "", err
	}
	path := updateJournalPath(executable)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", errors.New("An earlier update recovery record exists, or the app folder is not writable. No new update was started.")
	}
	_, writeErr := f.Write(b)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", errors.New("Could not save the update recovery record. No update was started.")
	}
	return path, nil
}

// recoverDesktopUpdate is called at ordinary startup after configuration loads.
// It NEVER restores/executes a backup or trusts unsigned local path fields.
// A currently running signed new binary may safely archive leftover records.
// If the executable cannot launch, this hook cannot help: manual recovery is
// required. An active helper owns its transaction until its handshake finishes.
func recoverDesktopUpdate() string {
	if os.Getenv("DECOMPQUEST_UPDATE_READY") != "" {
		return ""
	}
	executable, err := os.Executable()
	if err != nil {
		return "Could not inspect update recovery. Keep any previous-app backup safe."
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return "Could not inspect update recovery. Keep any previous-app backup safe."
	}
	key, _ := base64.StdEncoding.DecodeString(updatePublicKey)
	message, err := recoverUpdateFiles(executable, key, currentUpdateSequence(), version)
	if err != nil {
		return err.Error()
	}
	return message
}

func recoverUpdateFiles(executable string, key ed25519.PublicKey, sequence uint64, currentVersion string) (string, error) {
	manual := errors.New("An interrupted update needs manual recovery. No backup was executed or deleted. Keep the previous-app backup safe; reinstall an official verified download if this app cannot run.")
	if !filepath.IsAbs(executable) || filepath.Clean(executable) != executable {
		return "", manual
	}
	parent := filepath.Dir(executable)
	real, err := filepath.EvalSymlinks(parent)
	if err != nil || real != parent {
		return "", manual
	}
	path := updateJournalPath(executable)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 512<<10 {
		return "", manual
	}
	f, err := os.Open(path)
	if err != nil {
		return "", manual
	}
	b, err := io.ReadAll(io.LimitReader(f, (512<<10)+1))
	f.Close()
	if err != nil || len(b) > 512<<10 {
		return "", manual
	}
	var journal updateRecoveryJournal
	if json.Unmarshal(b, &journal) != nil || sequence == 0 {
		return "", manual
	}
	// Expiry prevents NEW installation. It need not prevent cleanup after the
	// exact signed executable is already running. Sequence and version remain
	// exact, and this routine performs no installation or execution whatsoever.
	m, err := verifyUpdateManifest(journal.Envelope, key, sequence-1, time.Unix(0, 0))
	if err != nil || m.Sequence != sequence || strings.TrimPrefix(m.Version, "v") != strings.TrimPrefix(currentVersion, "v") {
		return "", manual
	}
	a, err := platformUpdateAsset(m)
	if err != nil {
		return "", manual
	}
	hash, err := hashRecoveryFile(executable)
	if err != nil || !strings.EqualFold(hash, a.SHA256) {
		return "", manual
	}
	backup := executable + ".previous"
	backupInfo, backupErr := os.Lstat(backup)
	if backupErr != nil && !os.IsNotExist(backupErr) {
		return "", manual
	}
	if backupErr == nil && (!backupInfo.Mode().IsRegular() || backupInfo.Size() <= 0 || backupInfo.Size() > maxUpdateBytes) {
		return "", manual
	}
	// All destination paths are generated by this app, never read from the
	// journal. Archive instead of deleting; the backup is not authenticated code.
	dir, err := os.MkdirTemp(parent, "decompquest-recovery-")
	if err != nil {
		return "", manual
	}
	if backupErr == nil {
		if err := os.Rename(backup, filepath.Join(dir, "previous-app")); err != nil {
			return "", manual
		}
	}
	if err := os.Rename(path, filepath.Join(dir, "update-journal.json")); err != nil {
		return "", manual
	}
	_ = os.WriteFile(filepath.Join(dir, "result.txt"), []byte("The running app matched the signed release. Interrupted-update files were preserved here; no backup was executed."), 0600)
	return "The running app matches its signed release. Interrupted-update files were safely archived; your settings and work were not changed.", nil
}
