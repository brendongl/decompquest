package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFightsCountOnlyRealChecks(t *testing.T) {
	dataDir = t.TempDir()
	loadState()
	withState(func() {
		st.Pieces = []*Piece{{ID: "old", Project: "g", Function: "f", Status: "tricky"}, {ID: "now", Project: "g", Function: "f", Status: "working"}}
	})
	noteCheck("g", "f", "NOT A MATCH (40.00%)\ndiff\nMATCH 40.000% for f\n")
	noteCheck("g", "f", "MATCH 31.500% for f")
	noteCheck("g", "f", "the check could not run")
	noteCheck("g", "other", "MATCH 90.000% for other")
	got := currentFights([]Piece{{ID: "old", Status: "tricky"}, {ID: "now", Status: "working"}})
	if len(got) != 1 || got["now"].Checks != 2 || got["now"].Best != 40 || got["now"].Match != 31.5 {
		t.Fatalf("fights: %+v", got)
	}
	if left := currentFights([]Piece{{ID: "now", Status: "ready"}}); len(left) != 0 {
		t.Fatalf("a finished piece still has a fight: %+v", left)
	}
}

func TestAlmostDoneFunctionsWaitForEasierOnes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.cpp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fn := func(name string, size int, match float64) FnInfo {
		return FnInfo{Name: name, Unit: "u", Source: "a.cpp", Size: size, Match: match}
	}
	r := &Report{Fns: map[string]FnInfo{"stuck": fn("stuck", 900, 99.97), "near": fn("near", 400, 97), "far": fn("far", 900, 5)}}
	got := pickTargets(r, dir, nil, 3)
	if len(got) != 3 || got[0].Name != "near" || got[1].Name != "stuck" || got[2].Name != "far" {
		t.Fatalf("order: %+v", got)
	}
}

func TestPromptSaysTheEditToolsWork(t *testing.T) {
	if p := buildPrompt(Project{}, FnInfo{}, true); !strings.Contains(p, "edit_file and write_file do work here") {
		t.Fatal("Codex tells the AI its folder is read-only; the prompt has to correct that")
	}
}
