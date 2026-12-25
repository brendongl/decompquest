package main

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestLiveWorkersKeepIndependentActivity(t *testing.T) {
	isolateShift(t)
	t.Setenv("SPARECYCLES_CONTAINER", "1")
	cfg.Provider, cfg.Workers, cfg.ShiftActive = "codex", 2, true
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

	both := snapshot("localhost")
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
	if len(view.Log) != 0 || len(view.Workers) != 2 || len(view.Workers[0].Log) != 0 || len(view.Workers[1].Log) != 0 {
		t.Fatal("view-only dashboard must show progress without logs")
	}
	two.Log[0] = "changed snapshot"
	finishPiece(a, "tricky", 0, "Paused")
	left := snapshot("localhost")
	if len(left.Workers) != 1 || left.PieceID != b.ID || left.Mode != "verifying" || left.Reason != "Checking Second" || len(left.Log) != 60 || left.Log[0] != "second" {
		t.Fatalf("lost remaining worker or shared its log: %+v", left)
	}
	second.setStatus("working", "Second look")
	if two.Mode != "verifying" || both.Workers[0].PieceID != a.ID {
		t.Fatal("an earlier snapshot changed after unlocking")
	}
	finishPiece(b, "ready", 100, "Done")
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
