package main

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPoolUsageStopsConcurrentSessions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result RunResult
		reason string
	}{
		{"reserve", RunResult{WeeklyPct: 75}, "Keeping your last 25%"},
		{"provider limit", RunResult{WeeklyPct: -1, LimitHit: true}, "Out of AI usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateShift(t)
			cfg.Provider, cfg.Workers, cfg.ShiftActive = "codex", 2, true
			ctx, cancel := context.WithCancel(context.Background())
			aiCtx, _ := beginDDPool(ctx)
			defer endDDPool()
			started, stopped := make(chan struct{}), make(chan struct{})
			go func() {
				close(started)
				<-aiCtx.Done()
				noteUsage(cfg, &Piece{}, RunResult{WeeklyPct: 70})
				close(stopped)
			}()
			defer func() {
				cancel()
				<-stopped
			}()
			<-started
			noteUsage(cfg, &Piece{}, RunResult{WeeklyPct: 74})
			if aiCtx.Err() != nil || stopReason() != "" {
				t.Fatal("stopped below the reserve")
			}
			noteUsage(cfg, &Piece{}, tc.result)
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("another worker kept spending usage")
			}
			if watchdogCheck(cancel) {
				t.Fatal("quota stopped the shift watchdog during verification")
			}
			if ctx.Err() != nil {
				t.Fatal("the completed candidate lost its local verification context")
			}
			if !strings.Contains(canWork(), tc.reason) || !strings.Contains(stopReason(), tc.reason) {
				t.Fatal("a late result from a canceled worker cleared the usage stop")
			}
			cfg.ShiftActive = false
			if !watchdogCheck(cancel) || ctx.Err() == nil {
				t.Fatal("the quota stop masked a shift-wide pause")
			}
		})
	}
}

func syntheticProvider(t *testing.T, provider, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture requires executable Python scripts")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("fixture requires Python 3")
	}
	t.Setenv("HOME", dataDir)
	bin := filepath.Join(toolsDir(), "bin", provider)
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!"+python+"\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestStreamingQuotaStopsRunningPool(t *testing.T) {
	for _, tc := range []struct{ provider, event string }{
		{"claude", `{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"seven_day":{"utilization":0.75}}}}`},
		{"codex", `{"rate_limits":{"secondary":{"window_minutes":10080,"used_percent":75}}}`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			isolateShift(t)
			cfg.Provider, cfg.Workers, cfg.ShiftActive = tc.provider, 16, true
			// Use normal process limits so systemd can start the synthetic provider.
			cfg.CPUPct, cfg.RAMPct = 50, 25
			t.Setenv("DQ_QUOTA_EVENT", tc.event)
			syntheticProvider(t, tc.provider, `
import os, sys, time
if "--help" in sys.argv: sys.exit()
print(os.environ["DQ_QUOTA_EVENT"], flush=True)
time.sleep(30)
`)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			aiCtx, _ := beginDDPool(ctx)
			defer endDDPool()
			peer, stop := context.WithCancel(aiCtx)
			defer stop()
			observed := false
			onLine := func(line string) {
				observed = line == tc.event
				if aiCtx.Err() == nil || peer.Err() == nil || !strings.Contains(canWork(), "Keeping your last 25%") {
					t.Error("stream event did not stop the reporter, peer and dispatch before session exit")
				}
			}
			var result RunResult
			if tc.provider == "codex" {
				result = runCodexConfined(aiCtx, dataDir, "test", "", "high", dataDir, onLine)
			} else {
				result = runAI(aiCtx, dataDir, "test", "check", "", tc.provider, onLine)
			}
			if !observed || ctx.Err() != nil || result.Err == nil || result.WeeklyPct != 75 {
				t.Fatalf("running session was not interrupted by its quota event: %+v", result)
			}
		})
	}
}

func TestSingleWorkerLateResultAfterQuotaRefresh(t *testing.T) {
	isolateShift(t)
	cfg.Provider, cfg.Workers, cfg.ShiftActive = "codex", 1, true
	syntheticProvider(t, "codex", `
import sys, time
sys.stdin.readline()
print('{"id":0,"result":{}}', flush=True)
sys.stdin.readline()
sys.stdin.readline()
print('{"id":1,"result":{"rateLimits":{"secondary":{"usedPercent":75,"windowDurationMins":10080,"resetsAt":%d}}}}' % (time.time()+3600), flush=True)
`)
	last := quotaLastAttempt
	quotaLastAttempt = time.Time{}
	defer func() { quotaLastAttempt = last }()
	func() {
		aiCtx, _ := beginDDPool(context.Background())
		defer endDDPool()
		r := httptest.NewRequest("POST", "http://127.0.0.1/api/usage/refresh", strings.NewReader("{}"))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		if w.Code != 200 || aiCtx.Err() == nil || !st.ResetAt.After(time.Now()) {
			t.Fatalf("account refresh did not cancel the session: %d %s", w.Code, w.Body.String())
		}
		reset, observed := st.ResetAt, st.UsageAt
		pc := &Piece{}
		noteUsage(cfg, pc, RunResult{WeeklyPct: 70, ResetAt: time.Now().Add(-time.Hour), CostUSD: 1})
		if st.WeeklyPct != 75 || st.ResetAt != reset || st.UsageAt != observed || st.SpendWeek != 1 || pc.CostUSD != 1 {
			t.Fatal("late session changed the account reading or lost its cost")
		}
	}()
	if !strings.Contains(canWork(), "Keeping your last 25%") {
		t.Fatal("scheduler resumed spending after pool shutdown")
	}
}

func TestLiveWorkersKeepIndependentActivity(t *testing.T) {
	isolateShift(t)
	t.Setenv("SPARECYCLES_CONTAINER", "1")
	cfg.Provider, cfg.Workers, cfg.ShiftActive = "codex", 2, true
	beginDDPool(context.Background())
	defer endDDPool()
	a := &Piece{ID: "a", Title: "First", Status: "working"}
	b := &Piece{ID: "b", Title: "Second", Status: "working"}
	st.Pieces = []*Piece{a, b}
	snapshot := func(host string) Live {
		r := httptest.NewRequest("GET", "http://"+host+"/api/state", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		return buildState(r)["live"].(Live)
	}
	first := startWorkerLocked(a)
	first.log(" first line \n\n another ")
	second := startWorkerLocked(b)
	second.log("discard\n" + strings.Repeat("second\n", 59) + "latest")
	second.setStatus("verifying", "Checking Second")
	setLive("waiting", "No open pieces")
	liveLog("Hand-in failed")

	both := snapshot("localhost")
	if !slices.Equal(both.PoolLog, []string{"Hand-in failed"}) {
		t.Fatal("missing shared message while both workers are active")
	}
	both.PoolLog[0] = "changed snapshot"
	if both.Mode != "working" || both.Reason != "Working on 2 functions" || len(both.Workers) != 2 {
		t.Fatalf("pool status hid active work: %+v", both)
	}
	one, two := both.Workers[0], both.Workers[1]
	if one.PieceID != a.ID || one.Mode != "working" || !slices.Equal(one.Log, []string{"first line", "another"}) {
		t.Fatalf("first worker changed: %+v", one)
	}
	if two.PieceID != b.ID || two.Mode != "verifying" || len(two.Log) != 60 || two.Log[0] != "second" || two.Log[59] != "latest" {
		t.Fatalf("wrong verification activity: %+v", two)
	}
	view := snapshot("viewer.example")
	if len(view.PoolLog) != 0 {
		t.Fatal("shared activity leaked to a viewer")
	}
	if len(view.Log) != 0 || len(view.Workers) != 2 || len(view.Workers[0].Log) != 0 || len(view.Workers[1].Log) != 0 {
		t.Fatal("view-only dashboard must show progress without logs")
	}
	two.Log[0] = "changed snapshot"
	finishPiece(a, "tricky", 0, "Paused")
	liveLog("Stopping: usage limit")
	left := snapshot("localhost")
	if !slices.Equal(left.PoolLog, []string{"Hand-in failed", "Stopping: usage limit"}) {
		t.Fatal("shared messages changed or went to the last worker")
	}
	if len(left.Workers) != 1 || left.PieceID != b.ID || left.Mode != "verifying" || left.Reason != "Checking Second" || len(left.Log) != 60 || left.Log[0] != "second" {
		t.Fatalf("lost remaining worker or shared its log: %+v", left)
	}
	second.setStatus("working", "Second look")
	if two.Mode != "verifying" || both.Workers[0].PieceID != a.ID {
		t.Fatal("an earlier snapshot changed after unlocking")
	}
	finishPiece(b, "ready", 100, "Done")
	if !slices.Equal(snapshot("localhost").PoolLog, left.PoolLog) || len(snapshot("viewer.example").PoolLog) != 0 {
		t.Fatal("worker completion lost or exposed shared messages")
	}
	if idle := snapshot("localhost"); len(idle.Workers) != 0 || idle.PieceID != "" || idle.Reason != "No open pieces" {
		t.Fatalf("stale activity after final worker: %+v", idle)
	}
	if len(snapshot("viewer.example").Log) != 0 {
		t.Fatal("last worker's activity leaked after completion")
	}
	startWorkerLocked(a)
	if retry := snapshot("localhost"); retry.PieceID != a.ID || len(retry.Log) != 0 {
		t.Fatal("retry inherited a previous attempt's log")
	}
}

func TestSinglePieceLiveActivity(t *testing.T) {
	isolateShift(t)
	live = Live{Mode: "working", PieceID: "single", Reason: "Writing code"}
	liveLog("one\ntwo")
	finishPiece(&Piece{ID: "other"}, "tricky", 0, "Interrupted")
	got := liveSnapshotLocked(true)
	if got.PieceID != "single" || got.Reason != "Writing code" || len(got.Workers) != 0 || !slices.Equal(got.Log, []string{"one", "two"}) {
		t.Fatalf("single-piece activity changed: %+v", got)
	}
	finishPiece(&Piece{ID: "single"}, "ready", 100, "Done")
	if live.PieceID != "" || len(live.Log) != 2 {
		t.Fatal("finishing a single piece should clear its ID and keep the recent log")
	}
}
