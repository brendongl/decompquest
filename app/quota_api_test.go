package main

import (
	"context"
	"errors"
	"fmt"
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

func staleCodex(t *testing.T, reader func(context.Context) (accountQuota, error)) {
	t.Helper()
	isolateShift(t)
	cfg.Provider = "codex"
	st.WeeklyPct, st.UsageProvider, st.UsageAt = 31, "codex", time.Now().Add(-2*time.Hour)
	old, auto, manual := readCodexUsage, quotaLastAuto, quotaLastAttempt
	readCodexUsage, quotaLastAuto, quotaLastAttempt = reader, time.Time{}, time.Time{}
	t.Cleanup(func() { readCodexUsage, quotaLastAuto, quotaLastAttempt = old, auto, manual })
}

func TestClaudeCancelledWorkerKeepsReserveAndCosts(t *testing.T) {
	isolateShift(t)
	cfg.Provider, cfg.ShiftActive = "claude", true
	c := getConfig()
	reset := time.Now().Add(24 * time.Hour)
	first, peer := &Piece{}, &Piece{}
	started, done := make(chan struct{}), make(chan bool, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, stopped := runAISession(ctx, c, peer, func(ai context.Context) RunResult {
			earlier := RunResult{WeeklyPct: 70, ResetAt: reset, CostUSD: 1}
			close(started)
			<-ai.Done()
			return earlier
		})
		done <- stopped
	}()
	select {
	case <-started:
	case <-done:
		t.Fatal("peer did not start")
	}
	runAISession(ctx, c, first, func(context.Context) RunResult {
		return RunResult{WeeklyPct: 75, ResetAt: reset, CostUSD: 2}
	})
	select {
	case stopped := <-done:
		if !stopped {
			t.Fatal("peer was not interrupted")
		}
	case <-time.After(time.Second):
		cancel()
		<-done
		t.Fatal("reserve did not cancel the peer")
	}
	if st.WeeklyPct != 75 || !st.ResetAt.Equal(reset) || !strings.Contains(canWork(), "Keeping your last 25%") {
		t.Fatal("cancelled Claude session reopened work")
	}
	if st.SpendWeek != 3 || first.CostUSD != 2 || peer.CostUSD != 1 {
		t.Fatal("missing session costs")
	}
	st.ResetAt = time.Now().Add(-time.Minute)
	noteUsage(c, first, RunResult{WeeklyPct: 5, ResetAt: reset.Add(7 * 24 * time.Hour)})
	if st.WeeklyPct != 5 || canWork() != "" {
		t.Fatal("Claude usage did not reset for the new week")
	}
}

func TestPendingAccountCheckCannotUndoWorkerStop(t *testing.T) {
	for _, limit := range []bool{false, true} {
		t.Run(fmt.Sprintf("limit=%t", limit), func(t *testing.T) {
			reset := time.Now().Add(time.Hour)
			var worker func()
			staleCodex(t, func(context.Context) (accountQuota, error) {
				if worker != nil {
					worker()
					worker = nil
				}
				return accountQuota{ObservedAt: time.Now(), WeeklyPercent: 40, Windows: []quotaWindow{
					{Bucket: "codex", WindowDurationMins: 300, UsedPercent: 10},
					{Bucket: "codex", WindowDurationMins: 10080, UsedPercent: 40},
				}}, nil
			})
			startShift(1)
			worker = func() {
				res := RunResult{WeeklyPct: 75, ResetAt: reset}
				if limit {
					res.WeeklyPct, res.LimitHit = -1, true
				}
				noteUsage(getConfig(), &Piece{}, res)
			}
			freshenUsage()
			if limit {
				if !st.LimitUntil.Equal(reset) || !strings.Contains(canWork(), "Out of AI usage") {
					t.Fatal("pending account check cleared a worker limit")
				}
			} else if st.WeeklyPct != 75 || !st.ResetAt.Equal(reset) || !strings.Contains(canWork(), "Keeping your last 25%") {
				t.Fatal("pending account check lowered the worker's reserve reading")
			}
			st.UsageAt, quotaLastAuto = time.Time{}, time.Time{}
			freshenUsage()
			if st.WeeklyPct != 40 || canWork() != "" {
				t.Fatal("a later account check could not confirm recovery")
			}
		})
	}
}

func TestRefreshStopsActiveWorkAtReserve(t *testing.T) {
	observed := time.Now()
	reset := observed.Add(24 * time.Hour).Unix()
	staleCodex(t, func(context.Context) (accountQuota, error) {
		return accountQuota{ObservedAt: observed, WeeklyPercent: 75, Windows: []quotaWindow{
			{Bucket: "codex", WindowDurationMins: 10080, UsedPercent: 75, ResetsAt: reset},
		}}, nil
	})
	startShift(1)
	st.UsageAt = time.Now()
	if why := canWork(); why != "" {
		t.Fatal(why)
	}
	started := make(chan context.Context, 1)
	piece := &Piece{}
	launch("active", func(ctx context.Context) {
		_, stopped := runAISession(ctx, getConfig(), piece, func(ai context.Context) RunResult {
			started <- ai
			<-ai.Done()
			return RunResult{WeeklyPct: 70, ResetAt: observed.Add(-time.Hour), CostUSD: 1}
		})
		if !stopped || ctx.Err() != nil {
			t.Error("refresh must cancel only the AI session")
		}
	})
	defer stopRunner("active")
	var ctx context.Context
	select {
	case ctx = <-started:
	case <-time.After(time.Second):
		t.Fatal("attempt did not start")
	}
	if ctx.Err() != nil || stopReason() != "" {
		t.Fatal("attempt stopped before the new reading")
	}
	withState(func() { st.UsageAt = time.Now().Add(-2 * time.Hour) })
	freshenUsage()
	if ctx.Err() == nil || !strings.Contains(canWork(), "Keeping your last 25%") {
		t.Fatal("refresh did not stop work at the reserve")
	}
	for i := 0; i < 200 && running("active"); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if running("active") {
		t.Fatal("cancelled attempt still running")
	}
	if st.WeeklyPct != 75 || !st.UsageAt.Equal(observed) || st.ResetAt.Unix() != reset || !strings.Contains(canWork(), "Keeping your last 25%") {
		t.Fatal("cancelled session replaced the account reading or reopened work")
	}
	if st.SpendWeek != 1 || piece.CostUSD != 1 {
		t.Fatal("discarded the cancelled session's cost")
	}
}

func TestRefreshRespectsShortCodexLimit(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Unix()
	short := quotaWindow{Bucket: "codex", WindowDurationMins: 300, UsedPercent: 100, ResetsAt: reset}
	staleCodex(t, func(context.Context) (accountQuota, error) {
		return accountQuota{ObservedAt: time.Now(), WeeklyPercent: 40, Windows: []quotaWindow{
			short, {Bucket: "codex", WindowDurationMins: 10080, UsedPercent: 40},
		}}, nil
	})
	startShift(1)
	st.LimitProvider, st.LimitUntil = "codex", time.Now().Add(time.Hour)
	freshenUsage()
	if st.LimitUntil.Unix() != reset || !strings.Contains(canWork(), "Out of AI usage") {
		t.Fatal("weekly allowance overrode the exhausted five-hour window")
	}
	for _, bucket := range []string{"other", "codex"} {
		short.Bucket, short.UsedPercent = bucket, 10
		st.UsageAt, quotaLastAuto = time.Time{}, time.Time{}
		freshenUsage()
		if (canWork() == "") != (bucket == "codex") {
			t.Fatalf("unexpected recovery for %s: %q", bucket, canWork())
		}
	}
}

func TestUnverifiedCodexUsageDefersWorkDuringCooldown(t *testing.T) {
	for _, failure := range []error{errors.New("offline"), nil} {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			calls := 0
			staleCodex(t, func(context.Context) (accountQuota, error) {
				calls++
				if calls > 1 {
					return accountQuota{Provider: "codex", ObservedAt: time.Now(), WeeklyPercent: 40}, nil
				}
				return accountQuota{Provider: "codex", ObservedAt: time.Now(), WeeklyPercent: -1}, failure
			})
			startShift(1)
			for i := 0; i < 2; i++ {
				tick()
				if calls != 1 || st.WeeklyPct != 31 || canWork() == "" || !strings.Contains(live.Reason, "reserve") {
					t.Fatalf("unverified usage allowed: calls=%d usage=%v reason=%q", calls, st.WeeklyPct, live.Reason)
				}
			}
			quotaLastAuto = time.Now().Add(-16 * time.Minute)
			freshenUsage()
			if calls != 2 || st.WeeklyPct != 40 || canWork() != "" {
				t.Fatalf("verified retry did not allow work: calls=%d usage=%v reason=%q", calls, st.WeeklyPct, canWork())
			}
		})
	}
}

func TestStartWaitsForDashboardUsage(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	staleCodex(t, func(context.Context) (accountQuota, error) {
		close(started)
		<-release
		return accountQuota{Provider: "codex", ObservedAt: time.Now(), WeeklyPercent: 80}, nil
	})
	r := httptest.NewRequest(http.MethodPost, "http://localhost/api/usage/freshen", nil)
	r.Header.Set("X-SC", "1")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		newMux().ServeHTTP(w, r)
	}()
	select {
	case <-started:
	case <-done:
		t.Fatalf("dashboard check not started: %d", w.Code)
	}
	startShift(1)
	if canWork() == "" {
		t.Error("admitted work during the check")
	}
	ticked := make(chan struct{})
	go func() { tick(); close(ticked) }()
	select {
	case <-ticked:
		t.Error("scheduler did not wait for the dashboard check")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-done
	<-ticked
	if w.Code != 200 || !strings.Contains(live.Reason, "Keeping your last 25%") {
		t.Fatalf("new reading not enforced: %d %q", w.Code, live.Reason)
	}
}

func TestUsageRefreshRequiresConfigurationPost(t *testing.T) {
	called := make(chan struct{}, 8)
	staleCodex(t, func(context.Context) (accountQuota, error) {
		called <- struct{}{}
		return accountQuota{WeeklyPercent: 80, ObservedAt: time.Now()}, nil
	})
	mux := newMux()
	cfg.LinkSecret = "test-control-key"
	for _, host := range []string{"viewer.example", "relay.example", "localhost"} {
		for _, path := range []string{"state", "usage/refresh", "usage/freshen"} {
			method, want := http.MethodPost, http.StatusForbidden
			if path == "state" {
				method, want = http.MethodGet, http.StatusOK
			}
			r := httptest.NewRequest(method, "http://"+host+"/api/"+path, nil)
			r.Header.Set("X-SC", "1")
			if host == "localhost" {
				r.Header.Set("Origin", "https://other.example")
			} else if host == "relay.example" {
				r.Header.Set("X-SC-Remote", "1")
				r.Header.Set("X-SC-Key", cfg.LinkSecret)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("%s %s: got %d want %d", host, path, w.Code, want)
			}
		}
	}
	select {
	case <-called:
		t.Fatal("a viewer or cross-origin request started the usage reader")
	case <-time.After(50 * time.Millisecond):
	}
}
