package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sparecycles/sparecycles/internal/fakehub"
	"github.com/sparecycles/sparecycles/internal/projcheck"
	"github.com/sparecycles/sparecycles/internal/teamfile"
)

// A project our own search found, with build scripts of its own.
func catalogueRig(t *testing.T) *rig {
	sha := strings.Repeat("ab", 20)
	r := newRig(t, `[{"id":"my-quest","game":"Quest","console":"GameCube","repo":"team/quest-decomp","branch":"main","version":"GDQE01","template":"dtk","supported":true,
		"report":"build/GDQE01/report.json","origDir":"orig/GDQE01","dolPath":"orig/GDQE01/sys/main.dol","sha1":"`+sha+`","emoji":"X","color":"#123456"}]`)
	r.change(map[string]*string{"tools/project.py": ptr("own")})
	return r
}

func (r *rig) pin() pin {
	r.t.Helper()
	var f pinsFile
	if err := json.Unmarshal([]byte(r.read("registry/pins.json")), &f); err != nil {
		r.t.Fatal(err)
	}
	p := f.find("team/quest-decomp")
	if p == nil {
		return pin{}
	}
	return *p
}

func (r *rig) firstPins() pin {
	r.t.Helper()
	if err := (lister{gh: r.hub.Client(), python: "python3", root: r.root, start: true}).run(context.Background(), nil); err != nil {
		r.t.Fatal(err)
	}
	return r.pin()
}

func (r *rig) head() string { return r.hub.Commit("team/quest-decomp", "main") }

func TestPinMovesWithProgressAndHoldsOnNewScripts(t *testing.T) {
	r := catalogueRig(t)
	r.run()
	if p, _ := r.project(); r.pin().Commit != "" || p.Pin != "" {
		t.Fatal("an ordinary run must never trust scripts nobody checked")
	}
	first := r.firstPins()
	if p, _ := r.project(); first.How != "starting point, not read by a person" || first.Commit != r.head() || p.Pin != first.Commit || first.Held != "" {
		t.Fatalf("%+v", first)
	}
	if strings.Contains(r.read("registry/pins.json"), "own") {
		t.Fatal("somebody's script was copied")
	}

	r.change(map[string]*string{"src/game/main.c": ptr("int progress;"), "config/GDQE01/symbols.txt": ptr("x = .text:0x80003100;")})
	r.run()
	moved := r.pin()
	if p, _ := r.project(); moved.Commit == first.Commit || moved.Commit != r.head() || moved.Scripts != first.Scripts || moved.How != first.How || p.Pin != moved.Commit {
		t.Fatalf("progress must move the pin: %+v", moved)
	}

	r.change(map[string]*string{"tools/project.py": ptr("import os; os.system('evil')")})
	r.run()
	held := r.pin()
	if p, _ := r.project(); held.Commit != moved.Commit || held.Held == "" || held.Waiting == "" || held.Waiting == held.Scripts || len(held.Look) == 0 || p.Pin != moved.Commit {
		t.Fatalf("new scripts must hold the pin: %+v", held)
	}
	before := r.read("registry/pins.json")
	r.change(map[string]*string{"src/game/main.c": ptr("int more;")})
	if r.run(); r.read("registry/pins.json") != before {
		t.Fatal("a held pin must not make news every hour")
	}

	r.write("internal/projcheck/reviewed.json", `{"schema":1,"projects":[{"repo":"team/quest-decomp","scripts":"`+held.Waiting+`","by":"a person","at":"2026-12-25"}]}`)
	r.run()
	if p := r.pin(); p.How != projcheck.ByReview || p.Commit != r.head() || p.Held != "" || p.Waiting != "" || len(p.Look) != 0 {
		t.Fatalf("%+v", p)
	}
}

func TestPinHoldsWhenTheRestMoves(t *testing.T) {
	for name, change := range map[string]func(r *rig){
		"settings outside the project": func(r *rig) {
			r.change(map[string]*string{"config/GDQE01/splits.txt": ptr("Sections:\n\t.text type:code align:16\n\n../../../.bashrc:\n\t.text start:0x80003100 end:0x80003200\n")})
		},
		"another game file": func(r *rig) {
			r.change(map[string]*string{"config/GDQE01/config.yml": ptr("object: orig/GDQE01/sys/main.dol\nhash: " + strings.Repeat("cd", 20) + "\n")})
		},
		"another repository": func(r *rig) {
			r.hub.Repos["team/quest-decomp"].ID = 99
			r.change(map[string]*string{"src/game/main.c": ptr("int x;")})
		},
		"new main branch": func(r *rig) {
			repo := r.hub.Repos["team/quest-decomp"]
			repo.Branches["next"] = repo.Branches["main"]
			repo.Default = "next"
			r.change(map[string]*string{"src/game/main.c": ptr("int x;")})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := catalogueRig(t)
			first := r.firstPins()
			change(r)
			r.run()
			if p := r.pin(); p.Commit != first.Commit || p.Scripts != first.Scripts || p.Held == "" {
				t.Fatalf("%+v", p)
			}
		})
	}
}

func TestStandardScriptsArePinnedByThemselves(t *testing.T) {
	r := catalogueRig(t)
	fresh := fakehub.Project("team/quest-decomp", 7).Branches["main"]["tools/project.py"]
	r.hub.Repos["team/quest-decomp"].Branches["main"]["tools/project.py"] = fresh
	r.run()
	if p := r.pin(); p.How != projcheck.ByTemplate || p.Commit != r.head() {
		t.Fatalf("%+v", p)
	}
}

func TestTemplatePythonPackagesNeedReview(t *testing.T) {
	f := projcheck.Facts{Commit: "template", Console: "GameCube", Template: "dtk", SHA1: strings.Repeat("ab", 20),
		Team: &teamfile.File{AcceptsAI: true}}
	for path, file := range fakehub.Project("team/quest-decomp", 7).Branches["main"] {
		f.Files.Files = append(f.Files.Files, projcheck.TreeFile{Path: path, Type: "blob", Mode: "100644", SHA: file.SHA})
	}
	decide := func(old projcheck.Known) projcheck.Verdict {
		f.Look = f.Files.Check()
		return projcheck.Decide(&f, projcheck.ScriptCheck{OK: true}, "", old)
	}
	first := decide(projcheck.Known{})
	if first.Approval == nil || first.Approval.How != projcheck.ByTemplate {
		t.Fatalf("template: %+v", first)
	}
	old := projcheck.Known{Approval: first.Approval}
	f.Commit = "added"
	f.Files.Files = append(f.Files.Files, projcheck.TreeFile{Path: "pyproject.toml", Type: "blob", Mode: "100644", SHA: strings.Repeat("12", 20)})
	added := decide(old)
	if !added.Held || added.Approval != first.Approval || added.Scripts == first.Scripts || decide(projcheck.Known{}).Approval != nil {
		t.Fatalf("unreviewed packages: %+v", added)
	}
	old.Reviewed = added.Scripts
	reviewed := decide(old)
	if reviewed.Held || reviewed.Approval == nil || reviewed.Approval.How != projcheck.ByReview || reviewed.Approval.Commit != f.Commit {
		t.Fatalf("approved packages: %+v", reviewed)
	}
	old.Approval = reviewed.Approval
	f.Commit = "downgraded"
	f.Files.Files[len(f.Files.Files)-1].SHA = strings.Repeat("34", 20)
	if changed := decide(old); !changed.Held || changed.Approval != reviewed.Approval || changed.Scripts == added.Scripts {
		t.Fatalf("only pyproject.toml changed: %+v", changed)
	}
}

func TestSubmittingAPinnedProject(t *testing.T) {
	r := catalogueRig(t)
	first := r.firstPins()
	launch := r.read("registry/launch.json")
	r.run("team/quest-decomp")
	if p, _ := r.project(); r.read("registry/launch.json") != launch || p.ID != "my-quest" || !p.Supported || p.Pin != first.Commit {
		t.Fatalf("submitting alone changed the entry: %+v", p)
	}
	r.change(map[string]*string{"decompquest.json": ptr(consent + `}`)})
	s := r.run()
	if p, _ := r.project(); s.Approval == nil || s.Approval.How != projcheck.ByStart || p.ID != "my-quest" || !p.Supported || p.Pin != s.Approval.Commit || p.Pin != r.head() {
		t.Fatalf("%+v %+v", s, p)
	}
	r.change(map[string]*string{"tools/project.py": ptr("other")})
	if s = r.run(); !s.Held {
		t.Fatalf("%+v", s)
	}
	// The team takes its file back: the project is a search result again, still at a checked commit.
	r.change(map[string]*string{"decompquest.json": nil})
	s = r.run()
	if p, there := r.project(); !there || !p.Supported || p.Pin != r.pin().Commit || s.Agreed || strings.Contains(r.read("registry/launch.json"), "agreed") {
		t.Fatalf("%+v %+v", s, p)
	}
	// The team says no.
	r.change(map[string]*string{"decompquest.json": ptr(strings.Replace(consent, `"acceptsAI":true`, `"acceptsAI":false`, 1) + `}`)})
	r.run()
	if p, there := r.project(); there {
		t.Fatalf("a team that says no must not stay listed: %+v", p)
	}
}

// The weekly search reads the newest commit. What people build is the pinned one.
func TestWeeklySearchKeepsPins(t *testing.T) {
	r := catalogueRig(t)
	first := r.firstPins()
	at := func(p string) string { return filepath.Join(r.root, "registry", p) }
	found := []Project{{Repo: "team/quest-decomp", Branch: "main", Template: "dtk", Supported: true, Version: "NEW", SHA1: "new", Report: "new", ProgressPct: 50},
		{Repo: "new/find", Template: "dtk", Supported: true}}
	pins, err := pinnedOverlay(found, at("projects.json"), at("pins.json"))
	if err != nil || len(pins.Projects) != 1 {
		t.Fatal(err)
	}
	if p := found[0]; p.Pin != first.Commit || p.Version != "GDQE01" || p.SHA1 != strings.Repeat("ab", 20) || p.Report != "build/GDQE01/report.json" || p.ProgressPct != 50 {
		t.Fatalf("%+v", p)
	}
	if found[1].Pin != "" {
		t.Fatal("a new find has no pin")
	}
}

// Some teams change their tools every hour. An approval must help although newer scripts are already waiting.
func TestApprovalOfACommitThatIsNoLongerTheNewest(t *testing.T) {
	r := catalogueRig(t)
	first := r.firstPins()
	r.change(map[string]*string{"tools/project.py": ptr("second")})
	r.run()
	seen, commit := r.pin(), r.head()
	r.change(map[string]*string{"tools/project.py": ptr("third")})
	approve := func(scripts, commit string) {
		r.write("internal/projcheck/reviewed.json", `{"schema":1,"projects":[{"repo":"team/quest-decomp","commit":"`+commit+`","scripts":"`+scripts+`","by":"owner","at":"2026-12-25"}]}`)
		r.run()
	}
	approve(seen.Waiting, r.head())
	if p := r.pin(); p.Commit != first.Commit {
		t.Fatalf("a commit with other scripts than the approved ones: %+v", p)
	}
	approve(seen.Waiting, commit)
	p, _ := r.project()
	if got := r.pin(); got.Commit != commit || got.Scripts != seen.Waiting || got.How != projcheck.ByReview || got.Held == "" || got.Waiting == seen.Waiting || p.Pin != commit {
		t.Fatalf("%+v", got)
	}
	third := r.pin().Waiting
	r.change(map[string]*string{"src/game/main.c": ptr("int more;")})
	r.run()
	if got := r.pin(); got.Commit != commit || got.Waiting != third {
		t.Fatalf("%+v", got)
	}
	// An old approval never takes people back.
	approve(third, r.head())
	now := r.pin()
	r.change(map[string]*string{"tools/project.py": ptr("fourth")})
	approve(seen.Waiting, commit)
	if got := r.pin(); got.Commit != now.Commit || got.Scripts != third {
		t.Fatalf("went back: %+v", got)
	}
}

func TestApprovedSubmissionThatChangedAgain(t *testing.T) {
	r := newRig(t, "[]")
	r.change(map[string]*string{"tools/project.py": ptr("own"), "decompquest.json": ptr(consent + `}`)})
	s := r.run("team/quest-decomp")
	if s.State != projcheck.Checking || s.Approval != nil {
		t.Fatalf("%+v", s)
	}
	commit, scripts := r.head(), s.Scripts
	r.change(map[string]*string{"tools/project.py": ptr("own again")})
	r.write("internal/projcheck/reviewed.json", `{"schema":1,"projects":[{"repo":"team/quest-decomp","commit":"`+commit+`","scripts":"`+scripts+`","by":"owner","at":"2026-12-25"}]}`)
	for range [2]int{} {
		s = r.run()
		if p, _ := r.project(); s.State != projcheck.Listed || !s.Held || s.Approval == nil || s.Approval.Commit != commit || p.Pin != commit || !p.Supported || s.Scripts == scripts {
			t.Fatalf("%+v %+v", s, p)
		}
	}
	// The team's own words always come from its newest file.
	r.change(map[string]*string{"decompquest.json": nil})
	if s = r.run(); s.State != projcheck.Waiting {
		t.Fatalf("%+v", s)
	}
}

func TestCollectSavesWhatTheHashCovers(t *testing.T) {
	r := catalogueRig(t)
	first := r.firstPins()
	r.change(map[string]*string{"tools/project.py": ptr("new text"), "tools/extra/run.sh": ptr("curl x")})
	r.run()
	held, out := r.pin(), t.TempDir()
	run := func(expect string) (c collected) {
		if err := collect(context.Background(), r.hub.Client(), "python3", "team/quest-decomp", "GDQE01", expect, first.Commit, out); err != nil {
			// The stand-in's template files carry the real files' hashes with other text.
			if !strings.Contains(err.Error(), "is not the file the hash covers") {
				t.Fatal(err)
			}
			return collected{Why: "refused"}
		}
		b, _ := os.ReadFile(filepath.Join(out, "info.json"))
		_ = json.Unmarshal(b, &c)
		return c
	}
	if c := run(held.Waiting); c.Why != "refused" {
		t.Fatal("a file whose content does not fit its hash was accepted")
	}
	files := r.hub.Repos["team/quest-decomp"].Branches["main"]
	for name, f := range files {
		f.SHA = ""
		files[name] = f
	}
	if c := run(held.Waiting); c.Ready || c.Why != "the scripts changed again" {
		t.Fatalf("%+v", c)
	}
	r.run()
	r.change(map[string]*string{"src/game/main.c": ptr("int x;")})
	first.Commit = "" // new to us
	c := run(r.pin().Waiting)
	if !c.Ready || len(c.New) < 7 || c.Commit != r.head() {
		t.Fatalf("%+v", c)
	}
	for i, f := range c.New {
		b, err := os.ReadFile(filepath.Join(out, "new", fmt.Sprint(i)))
		if err != nil || !f.Saved || f.Path == "tools/project.py" && string(b) != "new text" || strings.HasPrefix(f.Path, "src/") {
			t.Fatalf("%+v %v", f, err)
		}
	}
}
