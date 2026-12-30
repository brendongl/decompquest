package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// One network drive that never answers must not hold up the other folders.
func TestExistingFoldersSkipsAnUnreachableDrive(t *testing.T) {
	dir := t.TempDir()
	first, last, file, hangs := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "file"), filepath.Join(dir, "hangs")
	for _, d := range []string{first, last} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	old := resolveFolder
	finished := make(chan struct{})
	resolveFolder = func(p string) (string, error) {
		if p == hangs {
			defer close(finished)
			<-release
		}
		return filepath.EvalSymlinks(p)
	}
	defer func() { close(release); <-finished; resolveFolder = old }()

	start := time.Now()
	got := existingFolders([]gameFolder{{hangs, "common"}, {first, "dolphin"}, {file, "common"}, {filepath.Join(dir, "missing"), "common"}, {last, "common"}}, 300*time.Millisecond)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("waited %s for a drive that does not answer", took)
	}
	want := []string{first, last}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if real, _ := filepath.EvalSymlinks(want[i]); got[i].Path != real && got[i].Path != want[i] {
			t.Fatalf("folder %d is %s, want %s", i, got[i].Path, want[i])
		}
	}
}
