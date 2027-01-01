package main

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Guard these with stMu so admission sees the reading and refresh status together.
var quotaRefreshing bool
var quotaLastAttempt time.Time
var quotaLastAuto time.Time
var readCodexUsage = refreshCodexQuota // tests replace it

// checkCodexUsage reads the account's usage and keeps it. The caller has already set quotaRefreshing.
func checkCodexUsage(ctx context.Context) (accountQuota, int, error) {
	defer func() {
		stMu.Lock()
		quotaRefreshing = false
		if !codexUsageCurrentLocked(time.Now()) {
			quotaLastAuto = time.Now()
		}
		stMu.Unlock()
	}()
	if !beginUpdateActivity() {
		return accountQuota{}, 409, errors.New("Wait for the app update to finish before checking usage.")
	}
	defer endUpdateActivity()
	q, err := readCodexUsage(ctx)
	if err != nil {
		return q, 400, err
	}
	if getConfig().Provider != "codex" {
		return q, 409, errors.New("Your selected provider changed during the check. The old account reading was not applied.")
	}
	if q.WeeklyPercent >= 0 {
		withState(func() {
			st.WeeklyPct, st.UsageProvider, st.UsageAt = q.WeeklyPercent, "codex", q.ObservedAt
			st.ResetAt = time.Time{}
			shortWindow, exhausted := false, q.WeeklyPercent >= 100
			for _, window := range q.Windows {
				if window.Bucket != "codex" {
					continue
				}
				shortWindow = shortWindow || window.WindowDurationMins < 10080
				exhausted = exhausted || window.UsedPercent >= 100
				if window.WindowDurationMins == 10080 && window.UsedPercent == q.WeeklyPercent && window.ResetsAt > 0 {
					st.ResetAt = time.Unix(window.ResetsAt, 0)
				}
			}
			// A limit hit doesn't identify the window. Confirm both before ending a wait early.
			if st.LimitProvider == "codex" && shortWindow && !exhausted && codexUsageCurrentLocked(time.Now()) {
				st.LimitUntil = time.Time{}
			}
		})
	}
	return q, 200, nil
}

func codexUsageCurrentLocked(now time.Time) bool {
	return st.UsageProvider == "codex" && st.WeeklyPct >= 0 && st.WeeklyPct <= 100 &&
		!st.UsageAt.After(now) && now.Sub(st.UsageAt) < time.Hour &&
		(st.ResetAt.IsZero() || now.Before(st.ResetAt))
}

func autoUsageDueLocked(c Config, now time.Time) bool {
	return c.SetupDone && c.Provider == "codex" && !quotaRefreshing &&
		!codexUsageCurrentLocked(now) && now.Sub(quotaLastAuto) >= 15*time.Minute
}

// freshenUsage replaces a reading older than an hour. Other apps use the same week, so an old
// number is wrong on the home screen and could let work start past the user's own limit.
// The check itself uses none of the plan. After a failed check it waits 15 minutes.
func freshenUsage() {
	c := getConfig()
	stMu.Lock()
	if !autoUsageDueLocked(c, time.Now()) {
		stMu.Unlock()
		return
	}
	quotaRefreshing = true
	stMu.Unlock()
	if _, _, err := checkCodexUsage(context.Background()); err != nil {
		logf("usage check: %v", err)
	}
}

func registerQuotaRoutes(post func(string, bool, func(http.ResponseWriter, *http.Request))) {
	post("/api/usage/auto", true, func(w http.ResponseWriter, r *http.Request) {
		freshenUsage()
		w.WriteHeader(http.StatusNoContent)
	})
	post("/api/usage/refresh", true, func(w http.ResponseWriter, r *http.Request) {
		if getConfig().Provider != "codex" {
			httpErr(w, 400, "Live refresh is available for connected Codex accounts. Claude usage is shown when its CLI reports it; API spending is tracked locally. Unknown usage is not zero.")
			return
		}
		stMu.Lock()
		if quotaRefreshing || time.Since(quotaLastAttempt) < time.Minute {
			stMu.Unlock()
			httpErr(w, 429, "Wait a minute before checking account usage again. This avoids repeatedly contacting your provider.")
			return
		}
		quotaRefreshing, quotaLastAttempt = true, time.Now()
		stMu.Unlock()
		q, code, err := checkCodexUsage(r.Context())
		if err != nil {
			httpErr(w, code, err.Error())
			return
		}
		writeJSON(w, q)
	})
}
