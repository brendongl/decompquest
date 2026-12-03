package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveDispatchCancelledBeforeOpening(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	root := t.TempDir()
	for _, ext := range []string{"zip", "rar", "7z", "tar", "dol.gz"} {
		_, err := unpackGameArchive(ctx, filepath.Join(root, "missing."+ext), root, 100)
		if err != context.Canceled {
			t.Errorf("%s opened instead of honoring cancellation: %v", ext, err)
		}
	}
}

func TestArchivesUseGeneratedPathsAndRespectBudget(t *testing.T) {
	for _, format := range []string{"zip", "tar", "tar.gz", "dol.gz"} {
		t.Run(format, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "game."+format)
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			payload := []byte("synthetic game data")
			if format == "zip" {
				w := zip.NewWriter(f)
				m, _ := w.Create("../../escaped.dol")
				m.Write(payload)
				w.Close()
			} else if format == "dol.gz" {
				w := gzip.NewWriter(f)
				w.Write(payload)
				w.Close()
			} else {
				var out io.Writer = f
				var gz *gzip.Writer
				if format == "tar.gz" {
					gz = gzip.NewWriter(f)
					out = gz
				}
				w := tar.NewWriter(out)
				w.WriteHeader(&tar.Header{Name: "../../escaped.dol", Mode: 0600, Size: int64(len(payload))})
				w.Write(payload)
				w.Close()
				if gz != nil {
					gz.Close()
				}
			}
			f.Close()
			output := t.TempDir()
			paths, err := unpackGameArchive(context.Background(), path, output, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			if len(paths) != 1 || filepath.Dir(paths[0]) != output {
				t.Fatal(paths)
			}
			b, _ := os.ReadFile(paths[0])
			if string(b) != string(payload) {
				t.Fatal("wrong content")
			}
			if _, err = unpackGameArchive(context.Background(), path, t.TempDir(), 4); err == nil {
				t.Fatal("ignored budget")
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err = unpackGameArchive(ctx, path, t.TempDir(), 1<<20); err == nil {
				t.Fatal("ignored cancellation")
			}
		})
	}
}

func TestZipImportChecksExactGameHash(t *testing.T) {
	isolateShift(t)
	root := t.TempDir()
	dol := filepath.Join(root, "game.dol")
	os.WriteFile(dol, []byte("correct fixture"), 0600)
	hash, _ := hashImport(context.Background(), dol)
	path := filepath.Join(root, "bundle.zip")
	f, _ := os.Create(path)
	w := zip.NewWriter(f)
	m, _ := w.Create("wrong.dol")
	m.Write([]byte("wrong fixture"))
	m, _ = w.Create("correct.dol")
	m.Write([]byte("correct fixture"))
	w.Close()
	f.Close()
	p := Project{ID: "fixture", DolPath: "orig/main.dol", SHA1: hash}
	if got := checkGameFileContext(context.Background(), p, path); !got.OK {
		t.Fatal(got)
	}
	b, _ := os.ReadFile(filepath.Join(gameDir(p.ID), p.DolPath))
	if string(b) != "correct fixture" {
		t.Fatal("saved wrong file")
	}
}
