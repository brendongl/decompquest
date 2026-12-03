package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestUpdateRecoveryFaultPhases(t *testing.T) {
	for _, phase := range []string{"before-backup", "after-backup", "after-replacement", "after-backup-archived", "unknown-current"} {
		t.Run(phase, func(t *testing.T) {
			m, newBytes, pub, priv := updateFixture(t)
			m.Assets[0].OS = runtime.GOOS
			m.Assets[0].Arch = runtime.GOARCH
			// An expired signed release may be cleaned up, but not newly installed.
			m.Expires = time.Now().Add(-time.Hour)
			root := t.TempDir()
			executable := filepath.Join(root, "app")
			old := []byte("previous executable")
			if err := os.WriteFile(executable, old, 0700); err != nil {
				t.Fatal(err)
			}
			journal, err := writeUpdateRecoveryJournal(executable, signTestUpdate(t, m, priv))
			if err != nil {
				t.Fatal(err)
			}
			currentSequence := uint64(11)
			currentVersion := "1.2.2"
			if phase != "before-backup" {
				if err := os.WriteFile(executable+".previous", old, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "after-replacement" || phase == "after-backup-archived" {
				os.WriteFile(executable, newBytes, 0700)
				currentSequence = m.Sequence
				currentVersion = m.Version
			}
			if phase == "after-backup-archived" {
				os.Rename(executable+".previous", filepath.Join(root, "already-preserved-backup"))
			}
			if phase == "unknown-current" {
				os.WriteFile(executable, []byte("unexpected executable"), 0700)
				currentSequence = m.Sequence
				currentVersion = m.Version
			}
			before, _ := os.ReadFile(executable)
			_, err = recoverUpdateFiles(executable, pub, currentSequence, currentVersion)
			after, _ := os.ReadFile(executable)
			if !bytes.Equal(before, after) {
				t.Fatal("recovery changed/executed current binary")
			}
			if phase == "after-replacement" || phase == "after-backup-archived" {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(journal); !os.IsNotExist(err) {
					t.Fatal("finished transaction journal not archived")
				}
				if _, err := os.Stat(executable + ".previous"); !os.IsNotExist(err) {
					t.Fatal("finished transaction backup not archived")
				}
				entries, _ := filepath.Glob(filepath.Join(root, "decompquest-recovery-*", "update-journal.json"))
				if len(entries) != 1 {
					t.Fatal("journal not preserved")
				}
				if phase == "after-replacement" {
					saved, _ := os.ReadFile(filepath.Join(filepath.Dir(entries[0]), "previous-app"))
					if !bytes.Equal(saved, old) {
						t.Fatal("backup bytes lost")
					}
				}
			} else {
				if err == nil {
					t.Fatal("unverified/original state silently finalized")
				}
				if _, err := os.Stat(journal); err != nil {
					t.Fatal("manual recovery journal removed")
				}
			}
		})
	}
}

func TestUpdateRecoveryRejectsTamperAndSymlinks(t *testing.T) {
	for _, kind := range []string{"signature", "journal-link", "backup-link", "current-link"} {
		t.Run(kind, func(t *testing.T) {
			m, b, pub, priv := updateFixture(t)
			m.Assets[0].OS = runtime.GOOS
			m.Assets[0].Arch = runtime.GOARCH
			root := t.TempDir()
			executable := filepath.Join(root, "app")
			os.WriteFile(executable, b, 0700)
			raw := signTestUpdate(t, m, priv)
			if kind == "signature" {
				raw[len(raw)-4] ^= 1
			}
			journal, err := writeUpdateRecoveryJournal(executable, raw)
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, "untouched")
			os.WriteFile(target, []byte("keep safe"), 0600)
			if kind != "signature" {
				path := journal
				if kind == "backup-link" {
					path = executable + ".previous"
				}
				if kind == "current-link" {
					path = executable
				}
				if _, err := os.Lstat(path); err == nil {
					os.Rename(path, path+".saved")
				}
				if err := os.Symlink(target, path); err != nil {
					t.Skip("symlinks unavailable")
				}
			}
			if _, err := recoverUpdateFiles(executable, pub, m.Sequence, m.Version); err == nil {
				t.Fatal("unsafe recovery accepted")
			}
			got, _ := os.ReadFile(target)
			if string(got) != "keep safe" {
				t.Fatal("symlink target changed")
			}
		})
	}
}

func TestUpdateRecoveryMissingExecutableNeedsManualHelp(t *testing.T) {
	m, b, pub, priv := updateFixture(t)
	m.Assets[0].OS = runtime.GOOS
	m.Assets[0].Arch = runtime.GOARCH
	root := t.TempDir()
	executable := filepath.Join(root, "app")
	os.WriteFile(executable, b, 0700)
	journal, err := writeUpdateRecoveryJournal(executable, signTestUpdate(t, m, priv))
	if err != nil {
		t.Fatal(err)
	}
	os.Rename(executable, executable+".previous")
	if _, err := recoverUpdateFiles(executable, pub, m.Sequence, m.Version); err == nil {
		t.Fatal("missing executable treated as recovered")
	}
	if _, err := os.Stat(journal); err != nil {
		t.Fatal("manual recovery record removed")
	}
	if _, err := os.Stat(executable + ".previous"); err != nil {
		t.Fatal("backup lost")
	}
}
