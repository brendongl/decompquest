package main

import (
	"net/http"
	"sync"
	"time"
)

var quotaMu sync.Mutex
var quotaRefreshing bool
var quotaLastAttempt time.Time

func registerQuotaRoutes(post func(string, bool, func(http.ResponseWriter, *http.Request))) {
	post("/api/usage/refresh", true, func(w http.ResponseWriter, r *http.Request) {
		if getConfig().Provider != "codex" {
			httpErr(w, 400, "Live refresh is available for connected Codex accounts. Claude usage is shown when its CLI reports it; API spending is tracked locally. Unknown usage is not zero.")
			return
		}
		quotaMu.Lock()
		if quotaRefreshing || time.Since(quotaLastAttempt) < time.Minute {
			quotaMu.Unlock()
			httpErr(w, 429, "Wait a minute before checking account usage again. This avoids repeatedly contacting your provider.")
			return
		}
		quotaRefreshing, quotaLastAttempt = true, time.Now()
		quotaMu.Unlock()
		defer func() { quotaMu.Lock(); quotaRefreshing = false; quotaMu.Unlock() }()
		if !beginUpdateActivity() {
			httpErr(w, 409, "Wait for the app update to finish before checking usage.")
			return
		}
		defer endUpdateActivity()
		q, err := refreshCodexQuota(r.Context())
		if err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		if getConfig().Provider != "codex" {
			httpErr(w, 409, "Your selected provider changed during the check. The old account reading was not applied.")
			return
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
				checkPoolUsageLocked()
			})
		}
		writeJSON(w, q)
	})
}
