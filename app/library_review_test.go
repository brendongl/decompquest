package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestReviewLinuxFIFOReplacementDoesNotBlock(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux nonblocking open regression")
	}
	if _, err := exec.LookPath("mkfifo"); err != nil {
		t.Skip("mkfifo unavailable")
	}
	root := t.TempDir()
	path := filepath.Join(root, "swapped.dol")
	if out, err := exec.Command("mkfifo", path).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v %s", err, out)
	}
	result := make(chan error, 1)
	go func() {
		f, err := openLibraryCandidate(root, path)
		if f != nil {
			f.Close()
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("FIFO was accepted as regular game file")
		}
	case <-time.After(time.Second):
		// Unblock a regressed blocking open so no goroutine survives this test.
		writer, err := os.OpenFile(path, os.O_RDWR, 0)
		if err == nil {
			writer.Close()
		}
		select {
		case <-result:
		case <-time.After(time.Second):
		}
		t.Fatal("opening replaced FIFO blocked")
	}
}

func TestReviewImportSuffix(t *testing.T) {
	for name, want := range map[string]string{
		"GAME.ISO.GZ": ".iso.gz", "backup.tar.gz": ".tar.gz",
		"game.dol.gz": ".dol.gz", "game.RVZ": ".rvz", "bundle.TGZ": ".tgz",
		"../../escape/game.iso.gz": ".iso.gz", "unsupported.txt.gz": ".gz",
	} {
		if got := importSuffix(name); got != want {
			t.Errorf("%q: got %q want %q", name, got, want)
		}
	}
}

func TestReviewImportBudgetIncludesNewFiles(t *testing.T) {
	isolateShift(t)
	cfg.DiskGB = 1
	// Sparse synthetic file avoids allocating a GiB of disk while exercising the
	// same logical-size accounting used by the application's work-folder limit.
	f, err := os.Create(filepath.Join(cfg.WorkDir, "new-import"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1 << 30); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got := importBudget(cfg.WorkDir); got != 0 {
		t.Fatalf("new file omitted from disk limit: budget=%d", got)
	}
}

func TestReviewOpenCandidateConfinement(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("handle confinement intentionally unsupported on this OS")
	}
	base := t.TempDir()
	root, outside := filepath.Join(base, "selected"), filepath.Join(base, "selected-other")
	for _, dir := range []string{root, outside} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "game.dol"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := openLibraryCandidate(root, filepath.Join(root, "game.dol"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	for _, path := range []string{root, filepath.Join(outside, "game.dol")} {
		if f, err := openLibraryCandidate(root, path); err == nil {
			f.Close()
			t.Errorf("accepted non-candidate %q", path)
		}
	}
	link := filepath.Join(root, "link.dol")
	if err := os.Symlink(filepath.Join(outside, "game.dol"), link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if f, err := openLibraryCandidate(root, link); err == nil {
		f.Close()
		t.Fatal("outside symlink accepted")
	}
	// Simulate a directory swapped to a symlink between enumeration and open.
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(sub, filepath.Join(root, "original-sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, sub); err != nil {
		t.Fatal(err)
	}
	if f, err := openLibraryCandidate(root, filepath.Join(sub, "game.dol")); err == nil {
		f.Close()
		t.Fatal("swapped directory escaped confinement")
	}
}

type reviewCancelReader struct {
	cancel context.CancelFunc
	read   bool
}

func (r *reviewCancelReader) Read(b []byte) (int, error) {
	if r.read {
		return 0, io.EOF
	}
	r.read = true
	b[0] = 'x'
	r.cancel()
	return 1, nil
}

func TestReviewCopyImportBudgetAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		data   string
		budget int64
		fail   bool
	}{
		{"exact", "four", 4, false}, {"short", "one", 4, false},
		{"over", "longer", 4, true}, {"zero", "x", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := copyImport(context.Background(), &out, bytes.NewBufferString(tc.data), tc.budget)
			if (err != nil) != tc.fail {
				t.Fatalf("error: %v", err)
			}
			if int64(out.Len()) > tc.budget {
				t.Fatal("wrote beyond budget")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	err := copyImport(ctx, &out, &reviewCancelReader{cancel: cancel}, 10)
	if err != context.Canceled || out.String() != "x" {
		t.Fatalf("mid-copy cancellation: %q %v", out.String(), err)
	}
	out.Reset()
	if err := copyImport(ctx, &out, bytes.NewBufferString("not read"), 10); err != context.Canceled || out.Len() != 0 {
		t.Fatalf("pre-copy cancellation: %q %v", out.String(), err)
	}
	importCopySlot <- struct{}{}
	err = copyImport(ctx, &out, bytes.NewBufferString("blocked"), 10)
	<-importCopySlot
	if err != context.Canceled {
		t.Fatalf("queued cancellation: %v", err)
	}
}

// Browser uploads use generated storage names. Keep enough of the original
// compound extension to recognise the image without trusting an archive path.
func TestReviewGzipUploadCompoundExtension(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".upload-fixture.iso.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write([]byte("synthetic image")); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	paths, err := unpackGameArchive(context.Background(), path, t.TempDir(), 100)
	if err != nil || len(paths) != 1 {
		t.Fatalf("compound extension upload rejected: %v %v", paths, err)
	}
	got, err := os.ReadFile(paths[0])
	if err != nil || string(got) != "synthetic image" {
		t.Fatalf("payload: %q %v", got, err)
	}
}

func TestReviewRollbackRestoresDirectory(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "game")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "verified"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := replaceImported(filepath.Join(root, "missing"), dest); err == nil {
		t.Fatal("expected staging failure")
	}
	got, err := os.ReadFile(filepath.Join(dest, "verified"))
	if err != nil || string(got) != "keep" {
		t.Fatalf("verified data lost: %q %v", got, err)
	}
}
