package main

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

var quotaMu sync.Mutex
var quotaRefreshing chan struct{} // closed after the reading has been applied
var quotaLastAttempt time.Time
var quotaLastAuto time.Time
var readCodexUsage = refreshCodexQuota // tests replace it

// checkCodexUsage reads the account's usage and keeps it. The caller has already set quotaRefreshing.
func checkCodexUsage(ctx context.Context) (accountQuota, int, error) {
	defer func() {
		quotaMu.Lock()
		close(quotaRefreshing)
		quotaRefreshing = nil
		quotaMu.Unlock()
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
			// Usage can come back early (a redeemed reset), so a fresh reading ends the wait.
			if st.LimitProvider == "codex" && q.WeeklyPercent < 100 {
				st.LimitUntil = time.Time{}
			}
			for _, window := range q.Windows {
				if window.Bucket == "codex" && window.WindowDurationMins == 10080 && window.UsedPercent == q.WeeklyPercent && window.ResetsAt > 0 {
					st.ResetAt = time.Unix(window.ResetsAt, 0)
				}
			}
		})
	}
	return q, 200, nil
}

// Caller holds stMu. Keep old readings for display only.
func codexUsageFresh() bool {
	age := time.Since(st.UsageAt)
	return st.UsageProvider == "codex" && st.WeeklyPct >= 0 && st.WeeklyPct <= 100 &&
		age >= 0 && age < time.Hour && (st.ResetAt.IsZero() || time.Now().Before(st.ResetAt))
}

// freshenUsage replaces a reading older than an hour. Other apps use the same week, so an old
// number is wrong on the home screen and could let work start past the user's own limit.
// The check itself uses none of the plan. After a failed check it waits 15 minutes.
func freshenUsage() {
	c := getConfig()
	if !c.SetupDone || c.Provider != "codex" {
		return
	}
	quotaMu.Lock()
	if done := quotaRefreshing; done != nil {
		quotaMu.Unlock()
		<-done
		return
	}
	stMu.Lock()
	fresh := codexUsageFresh()
	stMu.Unlock()
	if fresh || time.Since(quotaLastAuto) < 15*time.Minute {
		quotaMu.Unlock()
		return
	}
	quotaRefreshing, quotaLastAuto = make(chan struct{}), time.Now()
	quotaMu.Unlock()
	if _, _, err := checkCodexUsage(context.Background()); err != nil {
		logf("usage check: %v", err)
	}
}

func registerQuotaRoutes(post func(string, bool, func(http.ResponseWriter, *http.Request))) {
	post("/api/usage/freshen", true, func(w http.ResponseWriter, r *http.Request) {
		freshenUsage()
		writeJSON(w, struct{}{})
	})
	post("/api/usage/refresh", true, func(w http.ResponseWriter, r *http.Request) {
		if getConfig().Provider != "codex" {
			httpErr(w, 400, "Live refresh is available for connected Codex accounts. Claude usage is shown when its CLI reports it; API spending is tracked locally. Unknown usage is not zero.")
			return
		}
		quotaMu.Lock()
		if quotaRefreshing != nil || time.Since(quotaLastAttempt) < time.Minute {
			quotaMu.Unlock()
			httpErr(w, 429, "Wait a minute before checking account usage again. This avoids repeatedly contacting your provider.")
			return
		}
		quotaRefreshing, quotaLastAttempt = make(chan struct{}), time.Now()
		quotaMu.Unlock()
		q, code, err := checkCodexUsage(r.Context())
		if err != nil {
			httpErr(w, code, err.Error())
			return
		}
		writeJSON(w, q)
	})
}
