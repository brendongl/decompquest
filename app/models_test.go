package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestModelSelection(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		c := Config{Provider: provider, ReservePct: 25, ClaudeModel: "auto", CodexModel: "auto"}
		base, _ := chooseModel(c, 100, 1, -1)
		retry, _ := chooseModel(c, 100, 2, -1)
		large, _ := chooseModel(c, 1025, 1, -1)
		near, _ := chooseModel(c, 2000, 2, 70)
		if base == retry || retry != large || base != near {
			t.Fatal(provider, base, retry, large, near)
		}
		c.ClaudeModel, c.CodexModel = "my-model", "my-model"
		if got, _ := chooseModel(c, 3000, 2, 70); got != "my-model" {
			t.Fatal(got)
		}
		c.ClaudeModel, c.CodexModel = "default", "default"
		if got, _ := chooseModel(c, 100, 1, 0); got != "" {
			t.Fatal(got)
		}
	}
	for _, bad := range []string{"--help", "a b", "a\nmodel", "a;cmd", "$(cmd)"} {
		if validModel(bad) {
			t.Fatal("accepted invalid model", bad)
		}
	}
}

func TestQuotaIsNotBorrowedFromAnotherProvider(t *testing.T) {
	isolateShift(t)
	cfg.Provider, cfg.ShiftActive = "claude", true
	st.WeeklyPct, st.UsageProvider = 99, "codex"
	st.LimitUntil, st.LimitProvider = time.Now().Add(time.Hour), "codex"
	if got := canWork(); got != "" {
		t.Fatal(got)
	}
	cfg.Provider = "codex"
	if got := canWork(); got == "" {
		t.Fatal("same-provider limit was ignored")
	}
}

func TestWeeklyQuotaWindows(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  float64
	}{
		{`{"rate_limits":{"primary":{"window_minutes":300,"used_percent":80},"secondary":{"window_minutes":10080,"used_percent":16}}}`, 16},
		{`{"rateLimits":{"primary":{"windowDurationMins":10080,"usedPercent":25}}}`, 25},
		{`{"rate_limits":{"primary":{"window_minutes":300,"used_percent":80}}}`, -1},
		{`{"rate_limits":{"primary":{"window_minutes":10080,"used_percent":101}}}`, -1},
		{`{"rate_limits":{"primary":{"window_minutes":43200,"used_percent":50}}}`, -1},
	} {
		var value any
		if err := json.Unmarshal([]byte(tc.input), &value); err != nil {
			t.Fatal(err)
		}
		r := RunResult{WeeklyPct: -1}
		findRateLimits(value, &r)
		if r.WeeklyPct != tc.want {
			t.Fatalf("%s: got %v want %v", tc.input, r.WeeklyPct, tc.want)
		}
	}
}
