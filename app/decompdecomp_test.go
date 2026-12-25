package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestDecompdecompOverlayNames(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	cmd := exec.Command("python3", "-m", "unittest", "decompdecomp.test_dq_dd")
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("overlay name tests: %v\n%s", err, out)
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
