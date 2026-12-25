package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func TestConcurrentDDVerifierUpgrade(t *testing.T) {
	isolateShift(t)
	p := Project{ID: "game", Template: ddTemplate}
	stamp := filepath.Join(ddRoot(), "revision")
	for path, data := range map[string]string{stamp: "old", ddPython(): "", ddHelperPath(p.ID): "old helper"} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const callers = 8
	var started sync.WaitGroup
	started.Add(callers)
	var installs atomic.Int32
	install := func(context.Context) error {
		installs.Add(1)
		started.Wait() // keep the old environment stale until all callers launch
		return nil
	}
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			started.Done()
			results <- ensureDDVerifier(context.Background(), p, install)
		}()
	}
	for i := 0; i < callers; i++ {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if n := installs.Load(); n != 1 {
		t.Fatalf("installed the shared environment %d times", n)
	}
	if got, err := os.ReadFile(stamp); err != nil || string(got) != ddRevision {
		t.Fatalf("verifier revision = %q, %v", got, err)
	}
	if got, err := os.ReadFile(ddHelperPath(p.ID)); err != nil || !bytes.Equal(got, ddHelper) {
		t.Fatalf("shared helper missing or stale after upgrade: %v", err)
	}
}

func TestDDVerifierRetriesPartialInstall(t *testing.T) {
	isolateShift(t)
	p := Project{ID: "game", Template: ddTemplate}
	stamp := filepath.Join(ddRoot(), "revision")
	if err := os.MkdirAll(filepath.Dir(ddPython()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stamp, []byte(ddRevision), 0600); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("verifier installation interrupted")
	installs := 0
	install := func(context.Context) error {
		installs++
		if _, err := os.Stat(stamp); !os.IsNotExist(err) {
			t.Fatalf("revision still present during install %d: %v", installs, err)
		}
		if err := os.WriteFile(ddPython(), nil, 0600); err != nil {
			return err
		}
		if installs == 1 {
			return failed
		}
		return nil
	}
	if err := ensureDDVerifier(context.Background(), p, install); !errors.Is(err, failed) {
		t.Fatalf("first installation returned %v", err)
	}
	if _, err := os.Stat(stamp); !os.IsNotExist(err) || !fileExists(ddPython()) {
		t.Fatal("expected Python without a revision after the interrupted install")
	}
	if err := ensureDDVerifier(context.Background(), p, install); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(stamp); installs != 2 || err != nil || string(got) != ddRevision {
		t.Fatalf("after retry: %d installs, revision %q, %v", installs, got, err)
	}
}

func TestDecompdecompCatalogueEntryNeedsReviewedRepository(t *testing.T) {
	p, ok := ddApply(Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "welcomes", Template: "anything", SHA1: "other"})
	if !ok || p.Template != ddTemplate || p.SHA1 != ddRepos["ensapra/champions-of-norrath"] {
		t.Fatalf("reviewed save was not applied: %+v", p)
	}
	if _, ok := ddApply(Project{Repo: "somebody/else", Template: ddTemplate}); ok {
		t.Fatal("an unreviewed repository must not get this adapter")
	}
	if projectAvailable(Project{Repo: "somebody/else", Template: ddTemplate, Supported: true}) {
		t.Fatal("a catalogue entry must not enable the adapter by itself")
	}
	if p, _ := ddApply(Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "unknown"}); p.Supported {
		t.Fatal("unconfirmed AI policy must stay unsupported")
	}
}

func TestClaudeIsolationUsesOnlyFlagsTheCLIHas(t *testing.T) {
	got := isolationFlags("  --safe-mode                 Start\n  --setting-sources <s>  x\n")
	want := []string{"--safe-mode", "--setting-sources", ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

// The helper's replies are decoded into structs: a flag must not share a name with a count.
func TestDecompdecompReplyKeysDoNotClash(t *testing.T) {
	var rec struct {
		Done bool `json:"done"`
		ddTotals
	}
	if err := json.Unmarshal([]byte(`{"done":true,"total":3,"matched":2,"open":1,"total_bytes":8,"matched_bytes":4}`), &rec); err != nil {
		t.Fatal(err)
	}
	if !rec.Done || rec.Matched != 2 {
		t.Fatalf("%+v", rec)
	}
}

// The AI controls its own folder, so the check service must never follow a link out of it.
func TestCheckServiceRefusesLinks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	work, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	check := filepath.Join(work, ".check")
	if err := os.Mkdir(check, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(check, "request")); err != nil {
		t.Fatal(err)
	}
	if token, ok := takeCheckRequest(work); ok {
		t.Fatalf("followed a linked request: %q", token)
	}
	if err := os.Symlink(secret, filepath.Join(check, "response")); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckResponse(work, "answer"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(secret); string(got) != "keep me" {
		t.Fatalf("wrote through a link: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(check, "response")); string(got) != "answer" {
		t.Fatalf("response: %q", got)
	}
	if err := os.Rename(check, check+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, check); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckResponse(work, "answer"); err == nil {
		t.Fatal("wrote into a linked check folder")
	}
}

func TestSandboxNeverReadsMoreThanTheCLIPackage(t *testing.T) {
	if got := cliPackage(filepath.FromSlash("/usr/bin/codex")); got != filepath.FromSlash("/usr/bin/codex") {
		t.Fatalf("system install: %s", got)
	}
	in := filepath.FromSlash("/opt/npm/lib/node_modules/@openai/codex/bin/codex.js")
	if got := cliPackage(in); got != filepath.FromSlash("/opt/npm/lib/node_modules/@openai") {
		t.Fatalf("npm install: %s", got)
	}
}
