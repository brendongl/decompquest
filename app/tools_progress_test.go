package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadShowsSizeAndProgress(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 3<<20)
	fixtureToolClient(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
	})
	dst := filepath.Join(t.TempDir(), "tool")
	if err := downloadReporting(context.Background(), "https://fixture.invalid/tool", dst, downloadProgress("progress-test", "Downloading a tool")); err != nil {
		t.Fatal(err)
	}
	s := getInstall("progress-test")
	if s.GotBytes != 3<<20 || s.TotalBytes != 3<<20 || s.Step != "Downloading a tool (3.0 of 3.0 MB)" {
		t.Fatalf("%+v", s)
	}
	if sizeText(12<<20, 0) != "12 MB" {
		t.Fatal(sizeText(12<<20, 0))
	}
}

func TestEditedFileKeepsProjectLineEndings(t *testing.T) {
	dir := t.TempDir()
	unix, dos, edited := filepath.Join(dir, "unix.c"), filepath.Join(dir, "dos.c"), filepath.Join(dir, "edited.c")
	for p, text := range map[string]string{unix: "a\nb\n", dos: "a\r\nb\r\n"} {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for original, want := range map[string]string{unix: "a\nc\n", dos: "a\r\nc\r\n", "": "a\nc\n"} {
		if err := os.WriteFile(edited, []byte("a\r\nc\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := keepLineEndings(original, edited); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(edited); string(b) != want {
			t.Errorf("against %q: %q", filepath.Base(original), b)
		}
	}
}

func TestSeededSourceReusesBuildAndKeepsTimes(t *testing.T) {
	isolateShift(t)
	built := filepath.Join(verifyDir("seed"), "build", "tools", "tool")
	if err := os.MkdirAll(filepath.Dir(built), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(built, []byte("tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := seedSrc("seed"); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(srcDir("seed"), "build", "tools", "tool")
	a, _ := os.Stat(built)
	b, err := os.Stat(copied)
	if err != nil || !a.ModTime().Equal(b.ModTime()) {
		t.Fatalf("time not kept, so the tool would be downloaded again: %v", err)
	}
	// A private copy: the AI changing its tools must not change ours.
	if err := os.WriteFile(copied, []byte("evil"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(built); string(got) != "tool" {
		t.Fatal("the AI's copy shares files with the checking copy")
	}
	if err := seedSrc("seed"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(copied); string(got) != "evil" {
		t.Fatal("an existing copy was replaced")
	}
}

func TestLatestAssetNeedsNoAPI(t *testing.T) {
	_, url, err := latestAsset("owner/tool", "tool.zip")
	if err != nil || strings.Contains(url, "api.github.com") || url != "https://github.com/owner/tool/releases/latest/download/tool.zip" {
		t.Fatal(url, err)
	}
}

func TestCodexSignInStatus(t *testing.T) {
	for out, want := range map[string]bool{"Logged in using ChatGPT": true, "Not logged in": false, "": false} {
		if codexLoggedIn(out) != want {
			t.Errorf("%q should be %v", out, want)
		}
	}
}

func TestSmartAppControlBlockIsExplained(t *testing.T) {
	const blocked = "ninja.exe failed: CreateProcess: An Application Control policy has blocked this file."
	if why := blockedByWindows(blocked, true); !strings.Contains(why, "Smart App Control") {
		t.Fatal(why)
	}
	if blockedByWindows(blocked, false) != "" || blockedByWindows("ninja.exe failed: exit status 1", true) != "" {
		t.Fatal("an ordinary failure was blamed on Windows")
	}
}
