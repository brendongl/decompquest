package main

import (
	"strings"
	"time"
)

// A difficult function is not permanently abandoned. Give other functions a
// turn, then reconsider it in a later shift while preserving all usage limits.
func retryCoolingDown(p *Piece, now time.Time) bool {
	if p.Status == "declined" {
		return true // the team said no, or already has it: never send the same piece again
	}
	if p.Status != "tricky" || p.Attempts < 2 || p.Improved || p.RetryRequested {
		return false
	}
	if strings.Contains(p.Note, "Paused") || strings.Contains(p.Note, "Interrupted") || strings.Contains(p.Note, "usage mid-way") || strings.Contains(p.Note, "session failed") {
		return false
	}
	return now.Before(p.Updated.Add(6 * time.Hour))
}

// Repeated empty sessions often indicate a harness problem, not a hard function.
// A deliberate Start resets the guard; no automatic retry can spend indefinitely.
func recordEmptySession(empty bool) bool {
	stop := false
	withState(func() {
		if empty {
			st.EmptySessions++
		} else {
			st.EmptySessions = 0
		}
		stop = st.EmptySessions >= 3*ddWorkers()
	})
	return stop
}
