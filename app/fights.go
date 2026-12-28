package main

// What the fight scene shows: how often the AI has tested the piece it is on now, and how close it got.
// Only real checks are counted. Kept in memory: a fight ends when its piece does.

import (
	"regexp"
	"strconv"
	"sync"
	"time"
)

type fight struct {
	Checks int       `json:"n"`
	Match  float64   `json:"m"`    // the last check
	Best   float64   `json:"best"` // the best so far
	At     time.Time `json:"at"`
}

var (
	fightMu   sync.Mutex
	fights    = map[string]fight{} // piece ID -> its checks
	checkedAt = regexp.MustCompile(`(?m)^MATCH (\d+(?:\.\d+)?)%`)
)

// noteCheck records one answer of the check script for the piece being worked on.
func noteCheck(project, function, answer string) {
	found := checkedAt.FindStringSubmatch(answer)
	if found == nil {
		return // it did not compile or could not run: nothing was measured
	}
	match, err := strconv.ParseFloat(found[1], 64)
	if err != nil || match > 100 {
		return
	}
	id := ""
	stMu.Lock()
	for _, pc := range st.Pieces {
		if pc.Project == project && pc.Function == function && pc.Status == "working" {
			id = pc.ID
		}
	}
	stMu.Unlock()
	if id == "" {
		return
	}
	fightMu.Lock()
	defer fightMu.Unlock()
	f := fights[id]
	f.Checks, f.Match, f.Best, f.At = f.Checks+1, match, max(f.Best, match), time.Now()
	fights[id] = f
}

// checksOf is how often the AI has tested this piece in its current try.
func checksOf(id string) int {
	fightMu.Lock()
	defer fightMu.Unlock()
	return fights[id].Checks
}

// currentFights returns the checks of pieces that are still being worked on and forgets the rest.
func currentFights(pieces []Piece) map[string]fight {
	working := map[string]bool{}
	for _, pc := range pieces {
		if pc.Status == "working" {
			working[pc.ID] = true
		}
	}
	out := map[string]fight{}
	fightMu.Lock()
	defer fightMu.Unlock()
	for id, f := range fights {
		if working[id] {
			out[id] = f
		} else if time.Since(f.At) > time.Minute {
			delete(fights, id)
		}
	}
	return out
}
