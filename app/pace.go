package main

import "time"

const (
	usageWeek = 7 * 24 * time.Hour
	paceStart = 10.0 // share of the weekly allowance that may be used right after the reset
)

// paceWait spreads the allowed share of the week in a straight line from the weekly reset to the next one.
// It returns when work may go on, or zero when it may go on now. The provider's reading covers everything
// on the account, so the user's own use comes first.
func paceWait(used, top float64, reset, now time.Time) time.Time {
	start := min(paceStart, top)
	if used < start || top <= start {
		return time.Time{}
	}
	next := reset.Add(-usageWeek).Add(time.Duration((used - start) / (top - start) * float64(usageWeek)))
	if now.After(next) {
		return time.Time{}
	}
	return next
}
