package main

import (
	"testing"
	"time"
)

func TestPaceSpreadsTheWeek(t *testing.T) {
	begin := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	reset := begin.Add(usageWeek)
	for _, c := range []struct {
		used  float64
		after time.Duration
		wait  time.Duration // since the week began; 0 = work now
	}{
		{5, 0, 0}, {10, time.Minute, 0}, {30, 0, usageWeek / 2}, {30, usageWeek/2 + time.Minute, 0}, {49, usageWeek / 2, usageWeek * 39 / 40},
	} {
		got := paceWait(c.used, 50, reset, begin.Add(c.after))
		if c.wait == 0 && !got.IsZero() || c.wait != 0 && got.Sub(begin).Round(time.Second) != c.wait {
			t.Errorf("used %v after %v: %v", c.used, c.after, got)
		}
	}
	if !paceWait(7, 8, reset, begin).IsZero() {
		t.Error("a small allowance must not wait below its own top")
	}
}
