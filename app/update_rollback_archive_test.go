package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateRollbackArchiveRequiresObservedOriginal(t *testing.T) {
	for _, state := range []string{"restored", "changed", "backup", "journal"} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "app")
			if err := os.WriteFile(exe, []byte("original"), 0700); err != nil {
				t.Fatal(err)
			}
			envelope := []byte("already verified by helper")
			if _, err := writeUpdateRecoveryJournal(exe, envelope); err != nil {
				t.Fatal(err)
			}
			digest, err := hashRecoveryFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			switch state {
			case "changed":
				os.WriteFile(exe, []byte("unknown"), 0700)
			case "backup":
				os.WriteFile(exe+".previous", []byte("backup"), 0700)
			case "journal":
				envelope = []byte("different transaction")
			}
			err = archiveRestoredUpdate(updateJob{Executable: exe, Envelope: envelope}, digest)
			if state == "restored" {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(updateJournalPath(exe)); !os.IsNotExist(err) {
					t.Fatal("journal still blocks next update")
				}
				paths, _ := filepath.Glob(filepath.Join(dir, "decompquest-recovery-*", "update-journal.json"))
				if len(paths) != 1 {
					t.Fatal("journal not preserved")
				}
			} else {
				if err == nil {
					t.Fatal("unsafe restart permitted")
				}
				if _, err := os.Stat(updateJournalPath(exe)); err != nil {
					t.Fatal("recovery evidence removed", err)
				}
			}
		})
	}
}
