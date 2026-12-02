package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func sevenZipListingFixture(name string) string {
	return "archive\nType = 7z\nPhysical Size = 100\n----------\nPath = " + name + "\nSize = 4\nPacked Size = 8\nModified = \nAttributes = A_ -rw-r--r--\nCRC = 12345678\nEncrypted = -\nMethod = LZMA2:12\nBlock = 0\n"
}

func TestSevenZipListingStrict(t *testing.T) {
	base := sevenZipListingFixture("game.dol")
	if m, err := parseSevenZipListing(base, 10); err != nil || len(m) != 1 {
		t.Fatalf("valid listing: %v %v", m, err)
	}
	for name, raw := range map[string]string{
		"traversal": sevenZipListingFixture("../escape.dol"), "absolute": sevenZipListingFixture("/tmp/game.dol"),
		"control": sevenZipListingFixture("game\tdol"), "newline": sevenZipListingFixture("game.dol\nSize = 5"),
		"wildcard": sevenZipListingFixture("*.dol"), "duplicate field": strings.Replace(base, "Size = 4", "Size = 4\nSize = 4", 1),
		"encrypted":      strings.Replace(base, "Encrypted = -", "Encrypted = +", 1),
		"link":           strings.Replace(base, "-rw-r--r--", "lrwxrwxrwx", 1),
		"oversize":       strings.Replace(base, "Size = 4", "Size = 400", 1),
		"split":          strings.Replace(base, "Type = 7z", "Type = 7z\nVolumes = 2", 1),
		"duplicate path": base + "\n" + strings.Split(base, "----------\n")[1],
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseSevenZipListing(raw, 10); err == nil {
				t.Fatal("unsafe listing accepted")
			}
		})
	}
}

func TestSevenZipBoundedWriter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	w := &sevenZipBoundedWriter{dst: &out, left: 4, cancel: cancel}
	if _, err := w.Write([]byte("oversize")); err == nil || ctx.Err() == nil || out.Len() != 0 {
		t.Fatal("output limit did not cancel before writing")
	}
}

func TestSevenZipRealSynthetic(t *testing.T) {
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	tool := installedSevenZip()
	if tool == "" {
		t.Skip("7-Zip not installed; runtime evidence unavailable")
	}
	root := t.TempDir()
	name := "@literal game.dol"
	if err := os.WriteFile(filepath.Join(root, name), []byte("fake"), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(root, "fixture.7Z")
	cmd := exec.Command(tool, "a", "-t7z", "-bd", "--", archive, name)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthetic archive: %v %s", err, out)
	}
	if !archiveExtension(archive) {
		t.Fatal("7z upload/scan extension not registered")
	}
	paths, err := unpackGameArchive(context.Background(), archive, t.TempDir(), 100)
	if err != nil {
		for _, args := range [][]string{{"l", "-slt", "-sccUTF-8", "-bd", "--", archive}, {"x", "-so", "-spd", "-sccUTF-8", "-bd", "-mmt=1", "--", archive, name}} {
			out, e := exec.Command(tool, args...).CombinedOutput()
			t.Logf("fixture diagnostic: %v %s", e, out)
		}
		t.Fatal(err)
	}
	if len(paths) != 1 {
		t.Fatal(paths)
	}
	b, err := os.ReadFile(paths[0])
	if err != nil || string(b) != "fake" {
		t.Fatalf("payload: %q %v", b, err)
	}
	if _, err := unpackSevenZip(context.Background(), archive, t.TempDir(), 1); err == nil {
		t.Fatal("oversized archive accepted")
	}
	var overflow bytes.Buffer
	if err := runSevenZip(context.Background(), tool, root, &overflow, 1, "x", "-so", "-spd", "-bd", "--", archive, name); err == nil || overflow.Len() > 1 {
		t.Fatal("decoder output overflow not stopped")
	}
	encrypted := filepath.Join(root, "encrypted.7z")
	cmd = exec.Command(tool, "a", "-t7z", "-bd", "-ptest-fixture-password", "-mhe=on", "--", encrypted, name)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("encrypted fixture: %v %s", err, out)
	}
	if _, err := unpackSevenZip(context.Background(), encrypted, t.TempDir(), 100); err == nil {
		t.Fatal("encrypted archive accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := unpackSevenZip(ctx, archive, t.TempDir(), 100); err == nil {
		t.Fatal("cancelled import accepted")
	}
}
