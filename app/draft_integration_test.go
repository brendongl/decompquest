package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Exercise the actual provider process, attempt, independent build/verifier,
// draft persistence and next-attempt restore. All inputs are synthetic: these
// fixtures never invoke a real model, compiler, network endpoint or game file.
func TestDraftAttemptIndependentVerification(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX executable Python scripts; Windows runtime is separate evidence")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("fixture requires installed Python 3")
	}
	isolateShift(t)
	cfg.Provider, cfg.CPUPct, cfg.RAMPct = "claude", 50, 25
	cfg.ShiftActive = true
	cfg.StatsOptIn = false
	st.Tried = map[string]int{}
	st.ProjectPct = map[string]float64{}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("DQ_DRAFT_OBSERVED", filepath.Join(root, "observed"))
	t.Setenv("DQ_DRAFT_BUILDS", filepath.Join(root, "builds"))
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(venvBin("python")), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(python, venvBin("python")); err != nil {
		t.Fatal(err)
	}
	write(venvBin("ninja"), "#!"+python+"\n# Synthetic build already produced by configure.py.\n")
	write(filepath.Join(toolsDir(), "bin", "claude"), "#!"+python+"\n"+`
import os, pathlib, json, sys
if "--help" in sys.argv:
    print("--restricted x\n--tools x\n--strict-mcp-config x\n--mcp-config x\n--setting-sources x\n--no-session-persistence x\n--system-prompt x")
    sys.exit()
source = pathlib.Path(os.environ["DQ_DRAFT_SOURCE"])
with open(os.environ["DQ_DRAFT_OBSERVED"], "a") as f: f.write(source.read_text().strip()+"\n")
mode = os.environ["DQ_DRAFT_MODE"]
if mode != "unchanged": source.write_text(mode+"\n")
print(json.dumps({"type":"result", "result":"synthetic test", "is_error":False}))
`)
	p := Project{ID: "synthetic-draft", Game: "Synthetic fixture", Report: "build/report.json", Pin: testPin}
	t.Setenv("DQ_DRAFT_SOURCE", filepath.Join(srcDir(p.ID), "src/test.c"))
	write(filepath.Join(baseDir(p.ID), "src/test.c"), "99\n")
	write(manifestPath(p.ID), `{"__commit":"`+testPin+`"}`)
	write(filepath.Join(baseDir(p.ID), "configure.py"), `
import os, pathlib, json
value = pathlib.Path("src/test.c").read_text().strip()
match = 100 if value == "invalid-size" else float(value)
size = "101" if value == "invalid-size" else "100"
report = {"measures":{"total_code":"200", "matched_code":"0", "matched_code_percent":0},
 "units":[{"name":"unit", "metadata":{"source_path":"src/test.c"}, "functions":[
 {"name":"target", "size":size, "fuzzy_match_percent":match},
 {"name":"other", "size":"100", "fuzzy_match_percent":99}]}]}
pathlib.Path("build").mkdir(exist_ok=True)
pathlib.Path("build/report.json").write_text(json.dumps(report))
with open(os.environ["DQ_DRAFT_BUILDS"], "a") as f: f.write(str(pathlib.Path.cwd())+"\n")
`)
	target := FnInfo{Unit: "unit", Source: "src/test.c", Name: "target", Pretty: "target", Size: 100, Match: 99}
	base := &Report{TotalCode: 200, Fns: map[string]FnInfo{"unit|target": target, "unit|other": {Name: "other", Size: 100, Match: 99}}}
	fingerprint, err := treeFingerprint(desired(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i, mode := range []string{"99.5", "unchanged", "99.2", "99", "invalid-size"} {
		t.Setenv("DQ_DRAFT_MODE", mode)
		if err := attempt(ctx, p, base, target); err != nil {
			t.Fatalf("attempt %s: %v", mode, err)
		}
		d := loadDraft(p.ID, target, fingerprint)
		if d == nil || d.Match != 99.5 || string(d.Files["src/test.c"]) != "99.5\n" {
			t.Fatalf("%s lost or replaced best partial draft: %+v; piece: %+v", mode, d, st.Pieces)
		}
		if len(st.Pieces) != 1 || st.Pieces[0].Status != "tricky" || st.Pieces[0].BestMatch != 99.5 {
			t.Fatalf("%s incorrectly accepted/duplicated piece: %+v", mode, st.Pieces)
		}
		if fileExists(filepath.Join(acceptedDir(p.ID), "src/test.c")) {
			t.Fatal("partial or invalid candidate accepted")
		}
		if st.Pieces[0].Improved != (i == 0) {
			t.Fatalf("%s incorrectly marked as new improvement", mode)
		}
		if mode == "invalid-size" && st.Pieces[0].Match != 99 {
			t.Fatal("invalid 100% candidate advertised as checked progress")
		}
		if (mode == "unchanged" || mode == "99.2") && !strings.Contains(st.Pieces[0].Note, "Kept your previously checked 99.5000% draft") {
			t.Fatal("weaker attempt incorrectly described as a newly saved draft")
		}
	}
	observed, err := os.ReadFile(os.Getenv("DQ_DRAFT_OBSERVED"))
	if err != nil || string(observed) != "99\n99.5\n99.5\n99.5\n99.5\n" {
		t.Fatalf("next attempt did not restore draft: %q, %v", observed, err)
	}
	builds, err := os.ReadFile(os.Getenv("DQ_DRAFT_BUILDS"))
	if err != nil {
		t.Fatal(err)
	}
	// The baseline-unchanged fourth candidate is rejected before build. All other
	// candidates, including a restored unchanged draft, must rebuild independently.
	lines := strings.Fields(string(builds))
	if len(lines) != 4 {
		t.Fatalf("expected four independent checks, got %q", builds)
	}
	for _, dir := range lines {
		if dir != verifyDir(p.ID) {
			t.Fatalf("verification ran in agent tree: %s", dir)
		}
	}
}
