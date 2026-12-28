package main

import "testing"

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
