package main

import (
	"context"
	"net/http/httptest"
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
			if ctx.Err() != nil {
				t.Fatal("the completed candidate lost its local verification context")
			}
			if !strings.Contains(canWork(), tc.reason) || !strings.Contains(stopReason(), tc.reason) {
				t.Fatal("a late result from a canceled worker cleared the usage stop")
			}
		})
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
