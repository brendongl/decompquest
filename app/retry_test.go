package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEmptySessionGuardFollowsRunningPool(t *testing.T) {
	isolateShift(t)
	cfg.Provider, cfg.Workers = "codex", 2
	func() {
		_, size := beginDDPool(context.Background())
		defer endDDPool()
		if size != 2 {
			t.Fatal("expected a two-worker pool")
		}
		cfg.Workers = 16
		for i := 1; i <= 6; i++ {
			if recordEmptySession(true) != (i == 6) {
				t.Fatalf("saving a new worker count changed the running pool's guard at session %d", i)
			}
		}
	}()
	// The next project uses the ordinary DTK loop, with no decompdecomp pool.
	startShift(1)
	if recordEmptySession(true) || recordEmptySession(true) || !recordEmptySession(true) {
		t.Fatal("the saved 16-worker preference changed the single-worker guard")
	}
}

func TestManualRetryQueuesWithoutStartingOrChangingLimits(t *testing.T) {
	isolateShift(t)
	p := &Piece{ID: "retry-test", Status: "tricky", Attempts: 20, Updated: time.Now()}
	st.Pieces = []*Piece{p}
	st.WeeklyPct, st.SpendWeek = 90, 5
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/piece/retry", strings.NewReader(`{"id":"retry-test"}`))
	r.Header.Set("X-SC", "1")
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	if w.Code != 200 || !p.RetryRequested || retryCoolingDown(p, time.Now()) {
		t.Fatalf("retry not queued: %d %s", w.Code, w.Body.String())
	}
	if getConfig().ShiftActive || st.WeeklyPct != 90 || st.SpendWeek != 5 || p.Attempts != 20 {
		t.Fatal("retry bypassed shift/usage accounting")
	}
}

func TestRetryCooldownExpiresInsteadOfPermanentSkip(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	p := &Piece{Status: "tricky", Attempts: 2, Updated: now, Note: "No match yet"}
	if !retryCoolingDown(p, now) {
		t.Fatal("must allow other pieces a turn")
	}
	if retryCoolingDown(p, now.Add(6*time.Hour)) {
		t.Fatal("must retry after cooldown")
	}
	p.Attempts = 20
	if retryCoolingDown(p, now.Add(7*time.Hour)) {
		t.Fatal("attempt count must never permanently exclude a piece")
	}
	for _, note := range []string{"Paused before it finished", "Ran out of AI usage mid-way; will retry", "The AI session failed before verification."} {
		p.Note = note
		if retryCoolingDown(p, now) {
			t.Fatalf("interruption is not a difficult function: %s", note)
		}
	}
	p.Note, p.Status = "No match yet", "ready"
	if retryCoolingDown(p, now) {
		t.Fatal("completed work must not become a cooldown")
	}
}

func TestEmptySessionGuard(t *testing.T) {
	isolateShift(t)
	if recordEmptySession(true) || recordEmptySession(true) {
		t.Fatal("paused too early")
	}
	if !recordEmptySession(true) {
		t.Fatal("must stop wasting quota after three empty sessions")
	}
	if recordEmptySession(false) || st.EmptySessions != 0 {
		t.Fatal("a changed candidate must reset the streak")
	}
	st.EmptySessions = 3
	startShift(1)
	if st.EmptySessions != 0 {
		t.Fatal("explicit Start must reset the guard")
	}
}
