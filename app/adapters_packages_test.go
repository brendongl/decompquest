package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestProjectPackagesAreExactAndNeverClash(t *testing.T) {
	exact, version := regexp.MustCompile(`^[A-Za-z0-9_.-]+==[0-9][0-9A-Za-z.]*$`), map[string]string{}
	for repo, packages := range projectPackages {
		if repo != strings.ToLower(repo) {
			t.Errorf("%s is never found: names are compared in lower case", repo)
		}
		for _, pin := range packages {
			name := strings.ToLower(strings.Split(pin, "==")[0])
			if !exact.MatchString(pin) || version[name] != "" && version[name] != pin {
				t.Errorf("%s: %q is not one exact version for every game (%s)", repo, pin, version[name])
			}
			version[name] = pin
		}
	}
}

func TestProjectPackagesAreInstalledOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script in place of uv")
	}
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	calls, uv := filepath.Join(t.TempDir(), "calls"), filepath.Join(toolsDir(), "bin", "uv")
	for _, d := range []string{filepath.Dir(uv), filepath.Dir(venvBin("python"))} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fakeUV := func(rest string) {
		t.Helper()
		if err := os.WriteFile(uv, []byte("#!/bin/sh\necho \"$@\" >> '"+calls+"'\n"+rest+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, p := context.Background(), Project{ID: "fsa", Game: "Quest", Repo: "Sh1ftmaker/FSA"}

	fakeUV("exit 0")
	if err := ensureAdapterTools(ctx, Project{ID: "other", Repo: "them/other"}); err != nil || fileExists(calls) {
		t.Fatalf("a game that needs no packages: %v", err)
	}
	fakeUV("echo offline; exit 2")
	if err := ensureAdapterTools(ctx, p); err == nil || !strings.Contains(err.Error(), "offline") || !strings.Contains(err.Error(), "libclang==18.1.1") || !strings.Contains(err.Error(), "have not been changed") {
		t.Fatalf("failed install: %v", err)
	}
	fakeUV("exit 0")
	for i := 0; i < 2; i++ {
		if err := ensureAdapterTools(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	line := "pip install --python " + venvBin("python") + " --only-binary :all: --no-deps libclang==18.1.1 PyYAML==6.0.5\n"
	if b, _ := os.ReadFile(calls); string(b) != line+line { // the failed one, then once more
		t.Errorf("calls:\n%s", b)
	}
	if err := os.RemoveAll(filepath.Join(toolsDir(), "venv")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(venvBin("python")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureAdapterTools(ctx, p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(calls); strings.Count(string(b), line) != 3 {
		t.Errorf("a new Python did not get the packages:\n%s", b)
	}
}
