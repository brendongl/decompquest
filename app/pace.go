package main

import (
	"fmt"
	"math"
	"time"
)

const usageWeek = 7 * 24 * time.Hour

// Wait mode (setting paceWeek): what is left between "used when it was switched on" and the user's limit is
// spread evenly until the weekly reset. Whatever was used before it was switched on is the starting point and is never
// held against the user. After a reset the starting point is 0% at that reset. One day's share may be used ahead.

type paceBase struct {
	Used  float64   `json:"used"`
	Since time.Time `json:"since"`
	Reset time.Time `json:"reset"`
}

func (b paceBase) next(used, top float64, reset, now time.Time) paceBase {
	switch {
	case b.Reset.IsZero():
		return paceBase{used, now, reset}
	case math.Abs(reset.Sub(b.Reset).Hours()) > 1: // a new week
		return paceBase{0, reset.Add(-usageWeek), reset}
	case used < b.Used: // the provider gave usage back
		return paceBase{used, now, reset}
	}
	return b
}

func (b paceBase) perDay(top float64) float64 {
	if days := b.Reset.Sub(b.Since).Hours() / 24; days > 0 && top > b.Used {
		return (top - b.Used) / days
	}
	return 0
}

// waitUntil says when work may go on, or zero when it may go on now.
func (b paceBase) waitUntil(used, top float64, now time.Time) time.Time {
	rate := b.perDay(top)
	if rate <= 0 {
		return time.Time{}
	}
	next := b.Since.Add(time.Duration(((used-b.Used)/rate - 1) * 24 * float64(time.Hour)))
	if !next.After(now) {
		return time.Time{}
	}
	return next
}

// paceReason keeps the starting point up to date and returns the reason to wait, or "".
func paceReason(on bool, used, top float64, reset, now time.Time) string {
	stMu.Lock()
	defer stMu.Unlock()
	if !on {
		if !st.Pace.Reset.IsZero() {
			st.Pace = paceBase{} // switched off: next time starts from the use at that moment
			saveStateLocked()
		}
		return ""
	}
	if used < 0 || used >= top || !now.Before(reset) {
		return ""
	}
	if b := st.Pace.next(used, top, reset, now); b != st.Pace {
		st.Pace = b
		saveStateLocked()
	}
	next := st.Pace.waitUntil(used, top, now)
	if next.IsZero() {
		return ""
	}
	return fmt.Sprintf("Wait mode: today's share is used. Carries on around %s", next.Local().Format("Mon 15:04"))
}
