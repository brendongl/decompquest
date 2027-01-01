package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestQuotaRouteRejectsUnsupportedProviderWithoutStartingProcess(t *testing.T) {
	isolateShift(t)
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/usage/refresh", strings.NewReader(`{}`))
	r.Header.Set("X-SC", "1")
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Unknown usage is not zero") {
		t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
	}
}

func TestImportBlocksWorkFolderChangeButAllowsSameFolderSettings(t *testing.T) {
	isolateShift(t)
	if !beginUpdateActivity() {
		t.Fatal("activity blocked")
	}
	defer endUpdateActivity()
	post := func(body string) int {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", strings.NewReader(body))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		return w.Code
	}
	if got := post(`{"workDir":"/not-a-real-library"}`); got != 409 {
		t.Fatalf("active import folder switch: %d", got)
	}
	if got := post(`{"timeFormat":"12h"}`); got != 200 {
		t.Fatalf("unrelated preference blocked: %d", got)
	}
}

func TestOldUsageIsReadAgainBeforeWorkIsAllowed(t *testing.T) {
	isolateShift(t)
	calls, answer, fail := 0, 80.0, false
	old := readCodexUsage
	t.Cleanup(func() { readCodexUsage = old; quotaLastAuto = time.Time{} })
	readCodexUsage = func(context.Context) (accountQuota, error) {
		calls++
		if fail {
			return accountQuota{}, errors.New("no answer")
		}
		return accountQuota{Provider: "codex", ObservedAt: time.Now(), WeeklyPercent: answer}, nil
	}
	set := func(provider string, setup bool, age time.Duration) {
		quotaLastAuto = time.Time{}
		withConfig(func(c *Config) { c.Provider, c.SetupDone, c.ShiftActive, c.ReservePct = provider, setup, true, 25 })
		withState(func() { st.WeeklyPct, st.UsageProvider, st.UsageAt = 31, "codex", time.Now().Add(-age) })
	}
	set("claude", true, 100*time.Hour)
	freshenUsage()
	set("codex", false, 100*time.Hour)
	freshenUsage()
	set("codex", true, time.Minute)
	freshenUsage()
	if calls != 0 {
		t.Fatalf("checked %d times without a reason", calls)
	}
	set("codex", true, 6*24*time.Hour)
	tick()
	if calls != 1 || st.WeeklyPct != 80 {
		t.Fatalf("old reading kept: %d calls, %.0f%%", calls, st.WeeklyPct)
	}
	if why := canWork(); !strings.Contains(why, "Keeping your last 25%") {
		t.Fatalf("work allowed past the user's limit: %q", why)
	}
	fail = true
	set("codex", true, 6*24*time.Hour)
	freshenUsage()
	freshenUsage()
	if calls != 2 || st.WeeklyPct != 31 {
		t.Fatalf("a failed check must keep the reading and not repeat at once: %d calls, %.0f%%", calls, st.WeeklyPct)
	}
}

func staleCodexUsage(t *testing.T) {
	t.Helper()
	isolateShift(t)
	withConfig(func(c *Config) { c.Provider = "codex" })
	st.WeeklyPct, st.UsageProvider, st.UsageAt = 31, "codex", time.Now().Add(-2*time.Hour)
	old, auto, manual := readCodexUsage, quotaLastAuto, quotaLastAttempt
	quotaLastAuto, quotaLastAttempt = time.Time{}, time.Time{}
	t.Cleanup(func() { readCodexUsage, quotaLastAuto, quotaLastAttempt = old, auto, manual })
}

func TestStartDefersWorkDuringUsageRefresh(t *testing.T) {
	for _, path := range []string{"/api/usage/auto", "/api/usage/refresh"} {
		t.Run(path, func(t *testing.T) {
			staleCodexUsage(t)
			if path == "/api/usage/refresh" {
				st.UsageAt = time.Now() // even a recent reading can be superseded by Check now
			}
			started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			readCodexUsage = func(context.Context) (accountQuota, error) {
				close(started)
				<-release
				return accountQuota{Provider: "codex", ObservedAt: time.Now(), WeeklyPercent: 80}, nil
			}
			r := httptest.NewRequest(http.MethodPost, "http://localhost"+path, nil)
			r.Header.Set("X-SC", "1")
			w := httptest.NewRecorder()
			go func() {
				defer close(done)
				newMux().ServeHTTP(w, r)
			}()
			select {
			case <-started:
			case <-done:
				t.Fatalf("reader did not start: %d %s", w.Code, w.Body.String())
			}
			startShift(0)
			tick()
			if why := canWork(); why == "" || live.Mode != "waiting" || live.Reason != why || anyRunning() {
				t.Errorf("admitted work during refresh: %q, live %s %q", why, live.Mode, live.Reason)
			}
			close(release)
			<-done
			if why := canWork(); !strings.Contains(why, "Keeping your last 25%") {
				t.Fatalf("reserve not enforced after refresh: %q", why)
			}
		})
	}
}

func TestUnusableUsageDefersWorkThroughCooldown(t *testing.T) {
	for _, failure := range []string{"offline", "short window only"} {
		t.Run(failure, func(t *testing.T) {
			staleCodexUsage(t)
			observed := st.UsageAt
			calls := 0
			readCodexUsage = func(context.Context) (accountQuota, error) {
				calls++
				if calls > 1 {
					return accountQuota{Provider: "codex", ObservedAt: time.Now(), WeeklyPercent: 40}, nil
				}
				if failure == "offline" {
					return accountQuota{}, errors.New("offline")
				}
				return parseCodexAccountQuota([]byte(`{"rateLimits":{"primary":{"usedPercent":10,"windowDurationMins":300}}}`), time.Now())
			}
			startShift(0)
			for i := 0; i < 2; i++ {
				tick()
				if why := canWork(); why == "" || calls != 1 || st.WeeklyPct != 31 || st.UsageAt != observed {
					t.Fatalf("decision %q with %d calls, cached %.0f%% at %s", why, calls, st.WeeklyPct, st.UsageAt)
				}
			}
			quotaLastAuto = time.Now().Add(-16 * time.Minute)
			tick()
			if why := canWork(); why != "" || calls != 2 || st.WeeklyPct != 40 {
				t.Fatalf("did not recover: %q, %d calls, %.0f%%", why, calls, st.WeeklyPct)
			}
		})
	}
}

func TestAutomaticUsageRequiresConfigurationAndSameOrigin(t *testing.T) {
	staleCodexUsage(t)
	withConfig(func(c *Config) { c.LinkSecret = "test-control-key" })
	calls := 0
	readCodexUsage = func(context.Context) (accountQuota, error) {
		calls++
		return accountQuota{Provider: "codex", ObservedAt: time.Now(), WeeklyPercent: 40}, nil
	}
	mux := newMux()
	const local, remote = "http://localhost", "http://dashboard.example"
	for _, tc := range []struct {
		method, host, path, origin string
		want                       int
	}{
		{"GET", remote, "/api/state", "", 200},
		{"GET", local, "/api/state", "https://other.example", 200},
		{"POST", remote, "/api/usage/auto", remote, 403},
		{"POST", remote, "/api/usage/auto?k=test-control-key", remote, 403},
		{"POST", local, "/api/usage/auto", "https://other.example", 403},
		{"POST", local, "/api/usage/auto", "", 403},
		{"GET", local, "/api/state", "", 200},
	} {
		r := httptest.NewRequest(tc.method, tc.host+tc.path, nil)
		if r.URL.Query().Has("k") {
			r.Header.Set("X-SC-Remote", "1") // even a keyed internet controller cannot configure
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("X-SC", "1")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.want || calls != 0 {
			t.Fatalf("%+v: status %d, reader ran %d times", tc, w.Code, calls)
		}
		if tc.method == "GET" && strings.Contains(w.Body.String(), `"refreshDue":true`) != (tc.host == local) {
			t.Fatalf("wrong dashboard refresh hint for %s", tc.host)
		}
	}
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest(http.MethodPost, local+"/api/usage/auto", nil)
		r.Header.Set("Origin", local)
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusNoContent || calls != 1 || st.WeeklyPct != 40 {
			t.Fatalf("authorized dashboard: status %d, %d calls, %.0f%%", w.Code, calls, st.WeeklyPct)
		}
	}
}

func TestAutomaticUsagePreservesExhaustedShortWindow(t *testing.T) {
	staleCodexUsage(t)
	startShift(0)
	until := time.Now().Add(time.Hour)
	st.LimitProvider, st.LimitUntil = "codex", until
	short := 100.0
	readCodexUsage = func(context.Context) (accountQuota, error) {
		return accountQuota{Provider: "codex", WeeklyPercent: 31, ObservedAt: time.Now(), Windows: []quotaWindow{
			{Bucket: "codex", WindowDurationMins: 300, UsedPercent: short},
			{Bucket: "codex", WindowDurationMins: 10080, UsedPercent: 31},
		}}, nil
	}
	freshenUsage()
	if why := canWork(); !strings.Contains(why, "Out of AI usage") || st.LimitUntil != until {
		t.Fatalf("ended wait with exhausted five-hour window: %q", why)
	}
	short = 10
	st.ResetAt = time.Now().Add(-time.Second) // even a recent reading is stale once the week ends
	freshenUsage()
	if why := canWork(); why != "" || !st.LimitUntil.IsZero() {
		t.Fatalf("still waiting after both windows recovered: %q", why)
	}
}

func TestRefreshStopsActiveWorkAtReserve(t *testing.T) {
	staleCodexUsage(t)
	startShift(0)
	project, cancel := context.WithCancel(context.Background())
	runners["active"] = cancel
	defer func() { cancel(); delete(runners, "active") }()
	st.UsageAt = time.Now()
	observed := time.Now()
	piece := &Piece{Project: "active"}
	res := runAI(project, getConfig(), piece, func(ctx context.Context) RunResult {
		st.UsageAt = time.Now().Add(-2 * time.Hour)
		readCodexUsage = func(context.Context) (accountQuota, error) {
			if ctx.Err() != nil || stopReason() != "" {
				t.Fatal("a pending check interrupted work before confirming a limit")
			}
			return accountQuota{ObservedAt: observed, WeeklyPercent: 75}, nil
		}
		tick()
		if ctx.Err() == nil || !strings.Contains(stopReason(), "Keeping your last 25%") || !getConfig().ShiftActive {
			t.Fatalf("refresh did not interrupt the AI and leave the shift waiting: %v, %q", ctx.Err(), stopReason())
		}
		return RunResult{WeeklyPct: 31, ResetAt: time.Now().Add(time.Hour), CostUSD: 1, Err: errors.New("interrupted")}
	})
	tick()
	if res.Err != context.Canceled || project.Err() != nil || piece.CostUSD != 1 || st.SpendWeek != 1 {
		t.Fatalf("unexpected cancellation or accounting: %+v, %v, %v", res, project.Err(), st.SpendWeek)
	}
	if st.WeeklyPct != 75 || st.UsageAt != observed || !st.ResetAt.IsZero() || !strings.Contains(canWork(), "Keeping your last 25%") {
		t.Fatalf("cancelled session undid the account reading: %.0f%%, %v, %v", st.WeeklyPct, st.UsageAt, st.ResetAt)
	}
}

func TestDelayedRefreshCannotUndoSessionUsage(t *testing.T) {
	for name, percent := range map[string]float64{"weekly reserve": 80, "limit without a percentage": -1} {
		t.Run(name, func(t *testing.T) {
			staleCodexUsage(t)
			startShift(0)
			observed, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			readCodexUsage = func(context.Context) (accountQuota, error) {
				q := accountQuota{ObservedAt: time.Now(), WeeklyPercent: 31, Windows: []quotaWindow{
					{Bucket: "codex", WindowDurationMins: 300, UsedPercent: 10},
					{Bucket: "codex", WindowDurationMins: 10080, UsedPercent: 31},
				}}
				close(observed)
				<-release
				return q, nil
			}
			go func() { defer close(done); freshenUsage() }()
			select {
			case <-observed:
			case <-done:
				t.Fatal("automatic check did not run")
			}
			reset := time.Now().Add(time.Hour)
			noteUsage(getConfig(), &Piece{}, RunResult{WeeklyPct: percent, ResetAt: reset, LimitHit: percent < 0}, quotaRevision)
			close(release)
			<-done
			if canWork() == "" || st.ResetAt != reset || (percent >= 0 && st.WeeklyPct != percent) || (percent < 0 && st.LimitUntil != reset) {
				t.Fatalf("older check replaced session usage: %.0f%%, reset %v, limit %v", st.WeeklyPct, st.ResetAt, st.LimitUntil)
			}
		})
	}
}

func TestAutomaticUsageStartsShortWindowWait(t *testing.T) {
	staleCodexUsage(t)
	startShift(0)
	reset := time.Now().Add(2 * time.Hour).Unix()
	readCodexUsage = func(context.Context) (accountQuota, error) {
		return accountQuota{ObservedAt: time.Now(), WeeklyPercent: 31, Windows: []quotaWindow{
			{Bucket: "codex", WindowDurationMins: 300, UsedPercent: 100, ResetsAt: reset},
			{Bucket: "codex", WindowDurationMins: 10080, UsedPercent: 31},
		}}, nil
	}
	freshenUsage()
	if why := canWork(); !strings.Contains(why, "Out of AI usage") || st.LimitProvider != "codex" || st.LimitUntil.Unix() != reset {
		t.Fatalf("missed the first exhausted five-hour window: %q, until %v", why, st.LimitUntil)
	}
}
