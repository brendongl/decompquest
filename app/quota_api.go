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
var codexWorkerRevision uint64         // guarded by stMu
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
	stMu.Lock()
	before := codexWorkerRevision
	stMu.Unlock()
	q, err := readCodexUsage(ctx)
	if err != nil {
		return q, 400, err
	}
	c := getConfig()
	if c.Provider != "codex" {
		return q, 409, errors.New("Your selected provider changed during the check. The old account reading was not applied.")
	}
	var reset, exhaustedUntil time.Time
	shortKnown := false
	for _, window := range q.Windows {
		if window.Bucket != "codex" {
			continue
		}
		if window.WindowDurationMins == 300 {
			shortKnown = true
		}
		if window.WindowDurationMins == 10080 && window.UsedPercent == q.WeeklyPercent && window.ResetsAt > 0 {
			reset = time.Unix(window.ResetsAt, 0)
		}
		if window.UsedPercent >= 100 {
			until := time.Unix(window.ResetsAt, 0)
			if !until.After(q.ObservedAt) {
				until = q.ObservedAt.Add(time.Hour)
			}
			if until.After(exhaustedUntil) {
				exhaustedUntil = until
			}
		}
	}
	if q.WeeklyPercent >= 0 || !exhaustedUntil.IsZero() {
		withState(func() {
			// A worker may have reached a limit while the account request was
			// in flight. Only a subsequent check can relax that decision.
			unchanged := before == codexWorkerRevision
			if q.WeeklyPercent >= 0 && (unchanged || st.UsageProvider != "codex" || q.WeeklyPercent > st.WeeklyPct) {
				st.WeeklyPct, st.UsageProvider, st.UsageAt = q.WeeklyPercent, "codex", q.ObservedAt
				st.ResetAt = reset
			}
			if !exhaustedUntil.IsZero() {
				if st.LimitProvider != "codex" || exhaustedUntil.After(st.LimitUntil) {
					st.LimitProvider, st.LimitUntil = "codex", exhaustedUntil
				}
			} else if unchanged && st.LimitProvider == "codex" && shortKnown && q.WeeklyPercent >= 0 && q.WeeklyPercent < 100 {
				// A redeemed reset can end a wait early only when both windows have room.
				st.LimitUntil = time.Time{}
			}
			enforceAILimitsLocked(c)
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
