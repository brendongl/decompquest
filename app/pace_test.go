package main

import (
	"testing"
	"time"
)

func TestWaitModeStartsFromWhatWasAlreadyUsed(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	reset := now.Add(6 * 24 * time.Hour)
	b := paceBase{}.next(14, 20, reset, now) // 6% left for 6 days: 1% a day
	if b.Used != 14 || b.perDay(20) != 1 {
		t.Fatalf("base %+v, %v a day", b, b.perDay(20))
	}
	day := 24 * time.Hour
	for _, c := range []struct {
		used  float64
		after time.Duration
		wait  time.Duration
	}{{14, 0, 0}, {15, 0, 0}, {16, 0, day}, {16, day, 0}, {19, 2 * day, 4 * day}, {19, 4 * day, 0}} {
		got := b.waitUntil(c.used, 20, now.Add(c.after))
		if c.wait == 0 && !got.IsZero() || c.wait != 0 && got.Sub(now).Round(time.Second) != c.wait {
			t.Errorf("%v%% after %v: %v", c.used, c.after, got)
		}
	}
	if same := b.next(16, 20, reset.Add(time.Minute), now.Add(day)); same != b {
		t.Errorf("the starting point moved: %+v", same)
	}
	week := b.next(1, 20, reset.Add(usageWeek), reset.Add(time.Hour))
	if week.Used != 0 || !week.Since.Equal(reset) {
		t.Errorf("new week: %+v", week)
	}
	if back := b.next(3, 20, reset, now.Add(day)); back.Used != 3 {
		t.Errorf("usage given back: %+v", back)
	}
}

func TestWaitModeForgetsItsStartWhenSwitchedOff(t *testing.T) {
	isolateShift(t)
	now := time.Now()
	reset := now.Add(3 * 24 * time.Hour)
	if r := paceReason(true, 14, 20, reset, now); r != "" || st.Pace.Used != 14 {
		t.Fatalf("%q %+v", r, st.Pace)
	}
	if r := paceReason(true, 19, 20, reset, now); r == "" {
		t.Fatal("did not wait")
	}
	if r := paceReason(false, 19, 20, reset, now); r != "" || !st.Pace.Reset.IsZero() {
		t.Fatalf("%q %+v", r, st.Pace)
	}
}
