package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sparecycles/sparecycles/internal/fakehub"
	"github.com/sparecycles/sparecycles/internal/projcheck"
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
