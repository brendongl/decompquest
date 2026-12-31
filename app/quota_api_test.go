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
