package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPolicyBlockIsNeverRetried(t *testing.T) {
	isolateShift(t)
	p := &Piece{ID: "blocked", Status: "working", Match: 40, Attempts: 1}
	st.Pieces, st.Tried = []*Piece{p}, map[string]int{"k": 1}
	skipBlocked(p, "k")
	if p.Status != "tricky" || p.Match != 40 || !strings.Contains(p.Note, "will not ask again") || st.Tried["k"] != 0 {
		t.Fatalf("piece not set aside: %+v", p)
	}
	if !retryCoolingDown(p, time.Now().Add(1000*time.Hour)) {
		t.Fatal("a declined piece came back after the cooldown")
	}
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/piece/retry", strings.NewReader(`{"id":"blocked"}`))
	r.Header.Set("X-SC", "1")
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	if w.Code != 404 || p.RetryRequested {
		t.Fatalf("retry button re-sent a declined piece: %d", w.Code)
	}
}

func TestPolicyTextOnlyMatchesRefusals(t *testing.T) {
	for _, s := range []string{
		"API Error: Claude Code is unable to respond to this request, which appears to violate our Usage Policy",
		"Opus can't help with this. Start a new session to continue",
		`{"type":"error","message":"This request was blocked due to a misalignment policy violation."}`,
		`{"code":"content_policy_violation"}`, "This content was flagged for possible risk",
	} {
		if !policyText.MatchString(s) {
			t.Errorf("missed: %s", s)
		}
	}
	for _, s := range []string{"You've hit your limit", "Policy-restricted capacity is unavailable. Please try again later.", "connection refused", "invalid flag"} {
		if policyText.MatchString(s) {
			t.Errorf("wrongly treated as a refusal: %s", s)
		}
	}
}
