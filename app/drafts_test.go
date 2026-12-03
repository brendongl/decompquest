package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDraftResumeAndInvalidation(t *testing.T) {
	isolateShift(t)
	root := t.TempDir()
	source := filepath.Join(root, "test.c")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	baseline := map[string]string{"src/test.c": source}
	hash, err := treeFingerprint(baseline)
	if err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(root, "candidate.c")
	os.WriteFile(candidate, []byte("improved"), 0600)
	target := FnInfo{Unit: "unit", Name: "function", Match: 99}
	if err := saveDraft("test", target, hash, 99.5, map[string]string{"src/test.c": candidate}, nil); err != nil {
		t.Fatal(err)
	}
	d := loadDraft("test", target, hash)
	if d == nil || d.Match != 99.5 {
		t.Fatal("missing draft")
	}
	if err := restoreDraft("test", d); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(srcDir("test"), "src/test.c"))
	if err != nil || string(b) != "improved" {
		t.Fatal("not restored", err)
	}
	if err := saveDraft("test", target, hash, 99.2, map[string]string{"src/test.c": source}, nil); err != nil {
		t.Fatal(err)
	}
	if loadDraft("test", target, hash).Match != 99.5 {
		t.Fatal("regressed best draft")
	}
	os.WriteFile(source, []byte("new upstream"), 0600)
	next, _ := treeFingerprint(baseline)
	if next == hash || loadDraft("test", target, next) != nil {
		t.Fatal("stale draft reused")
	}
	if fileExists(filepath.Join(acceptedDir("test"), "src/test.c")) {
		t.Fatal("draft accepted without verification")
	}
	for _, bad := range []string{"../x.c", "/tmp/x.c", "a/../../x.c", "tools/tool.c", "C:/x.c", "a\\x.c", "a//x.c"} {
		if safeDraftPath(bad) {
			t.Fatal("unsafe path", bad)
		}
	}
}

func TestDraftCannotFollowSymlink(t *testing.T) {
	isolateShift(t)
	root := srcDir("test")
	os.MkdirAll(root, 0700)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := restoreDraft("test", &retryDraft{Files: map[string][]byte{"linked/x.c": []byte("bad")}}); err == nil {
		t.Fatal("followed symlink")
	}
	if fileExists(filepath.Join(outside, "x.c")) {
		t.Fatal("wrote outside source")
	}
}
