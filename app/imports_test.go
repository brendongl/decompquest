package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestImportPreservesVerifiedCopyOnWrongFileAndCancel(t *testing.T) {
	isolateShift(t)
	root := t.TempDir()
	input := filepath.Join(root, "game.dol")
	os.WriteFile(input, []byte("correct"), 0600)
	hash, _ := hashImport(context.Background(), input)
	p := Project{ID: "test", DolPath: "orig/main.dol", SHA1: hash}
	if gc := checkGameFileContext(context.Background(), p, input); !gc.OK {
		t.Fatal(gc)
	}
	os.WriteFile(input, []byte("wrong"), 0600)
	if gc := checkGameFileContext(context.Background(), p, input); gc.OK {
		t.Fatal("accepted wrong game")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if gc := checkGameFileContext(ctx, p, input); gc.OK {
		t.Fatal("ignored cancellation")
	}
	b, _ := os.ReadFile(filepath.Join(gameDir(p.ID), p.DolPath))
	if string(b) != "correct" {
		t.Fatal("lost previous copy")
	}
	original, _ := os.ReadFile(input)
	if string(original) != "wrong" {
		t.Fatal("changed original")
	}
}

func TestLibraryWalkBoundsAndCancellation(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.Mkdir(filepath.Join(root, "sub"), 0700)
	os.WriteFile(filepath.Join(root, "sub", "game.dol"), []byte("fixture"), 0600)
	os.WriteFile(filepath.Join(root, "ignored.txt"), []byte("fixture"), 0600)
	os.WriteFile(filepath.Join(outside, "hidden.dol"), []byte("fixture"), 0600)
	_ = os.Symlink(outside, filepath.Join(root, "shortcut"))
	count := 0
	if err := walkLibrary(context.Background(), root, func(path string) error { count++; return nil }); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("scanned unsupported file or outside folder", count)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := walkLibrary(ctx, root, func(string) error { t.Fatal("visited after cancel"); return nil }); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestReplaceImportRollback(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "game")
	os.WriteFile(dest, []byte("old"), 0600)
	if err := replaceImported(filepath.Join(root, "missing"), dest); err == nil {
		t.Fatal("expected failure")
	}
	b, _ := os.ReadFile(dest)
	if string(b) != "old" {
		t.Fatal("rollback lost original")
	}
}
