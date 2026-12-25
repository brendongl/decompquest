package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStartShiftDuringHandIn(t *testing.T) {
	isolateShift(t)
	oldProjects, oldCtx := projects, shCtx
	t.Cleanup(func() { projects, shCtx = oldProjects, oldCtx })
	p := Project{ID: "game", Template: "dtk", Supported: true}
	projects = []Project{{ID: "save", Template: ddTemplate}, p}
	cfg.Projects = []ProjectChoice{{ID: p.ID, Enabled: true, GameOK: true}}
	cfg.HandIn, cfg.RelayURL = "bot", "https://relay.invalid"
	source := filepath.Join(dataDir, "match.c")
	if err := os.WriteFile(source, []byte("match"), 0600); err != nil {
		t.Fatal(err)
	}
	saveAccepted(p.ID, map[string]string{"previous.c": source}, nil)
	if err := os.WriteFile(manifestPath(p.ID), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	st.Pieces = []*Piece{{Project: p.ID, Status: "ready", Source: "previous.c", Updated: time.Now().Add(-13 * time.Hour)}}

	// Block a real submission from the paused tick at the transport, while
	// it owns the same handMu used by both kinds of project.
	uploading, release := make(chan struct{}), make(chan struct{})
	oldTransport := http.DefaultTransport
	http.DefaultTransport = toolDownloadTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != cfg.RelayURL+"/api/bot/submit" {
			t.Errorf("unexpected upload to %s", r.URL)
		}
		close(uploading)
		<-release
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"prUrl":"pr"}`))}, nil
	})
	paused := make(chan struct{})
	var done chan struct{}
	go func() {
		defer close(paused)
		tick()
	}()
	defer func() {
		close(release)
		<-paused
		if done != nil {
			<-done
		}
		handMu.Lock()
		http.DefaultTransport = oldTransport
		handMu.Unlock()
	}()
	for _, event := range []chan struct{}{uploading, paused} {
		select {
		case <-event:
		case <-time.After(5 * time.Second):
			t.Fatal("paused tick did not start an independent upload")
		}
	}
	startShift(1)
	done = make(chan struct{})
	go func() {
		defer close(done)
		tickWithWorker(func(ctx context.Context, got Project) error {
			if got.ID != p.ID || ctx.Err() != nil {
				t.Errorf("unexpected worker %q, context error %v", got.ID, ctx.Err())
			}
			saveAccepted(got.ID, map[string]string{"match.c": source}, nil)
			return nil
		})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("starting work or saving a match waited for the upload")
	}
	if got, err := os.ReadFile(filepath.Join(acceptedDir(p.ID), "match.c")); err != nil || string(got) != "match" {
		t.Fatalf("worker did not save its match: %q, %v (shift: %s)", got, err, live.Reason)
	}
}

func TestResetAfterPRRechecksAfterWaitingForSave(t *testing.T) {
	isolateShift(t)
	const id = "game"
	if err := os.MkdirAll(acceptedDir(id), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(id), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	// Hold the save lock until cleanup has acquired handMu. At that point
	// any eligibility check made before taking both locks would be stale.
	acceptedMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		resetAfterPR(id)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for handMu.TryLock() {
		handMu.Unlock()
		if time.Now().After(deadline) {
			acceptedMu.Unlock()
			<-done
			t.Fatal("cleanup did not reach the save lock")
		}
		runtime.Gosched()
	}
	pc := &Piece{Project: id, Status: "working", Source: "match.c"}
	withState(func() { st.Pieces = append(st.Pieces, pc) })
	path := filepath.Join(acceptedDir(id), pc.Source)
	err := writeFileAtomic(path, []byte("match"))
	finishPiece(pc, "ready", 100, "")
	acceptedMu.Unlock()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{path: "match", manifestPath(id): "{}"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("cleanup lost %s: %q, %v", filepath.Base(path), got, err)
		}
	}
	finishPiece(pc, "accepted", 100, "")
	resetAfterPR(id)
	if fileExists(acceptedDir(id)) || fileExists(manifestPath(id)) {
		t.Fatal("cleanup left the completed project in place")
	}
}

func TestMaybeHandInBatchThresholds(t *testing.T) {
	isolateShift(t)
	oldRetry := handRetry
	t.Cleanup(func() { handRetry = oldRetry })
	for _, tc := range []struct {
		name, template string
		count          int
		oldest         time.Duration
		wantAttempt    bool
	}{
		{"DD below threshold", ddTemplate, 24, time.Minute, false},
		{"DD full batch", ddTemplate, 25, time.Minute, true},
		{"DD before deadline", ddTemplate, 2, 12*time.Hour - time.Minute, false},
		{"DD at deadline", ddTemplate, 2, 12 * time.Hour, true},
		{"standard below threshold", "dtk", 2, time.Minute, false},
		{"standard full batch", "dtk", 3, time.Minute, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Project{ID: "game", Template: tc.template}
			st.Pieces = nil
			for i := 0; i < tc.count; i++ {
				st.Pieces = append(st.Pieces, &Piece{Project: p.ID, Status: "ready", Updated: time.Now()})
			}
			st.Pieces[0].Updated = time.Now().Add(-tc.oldest)
			// No token or manifest in this fixture. Only an actual attempt
			// reaches handIn and schedules a retry, without any network access.
			handMu.Lock()
			defer handMu.Unlock()
			handRetry = map[string]time.Time{}
			maybeHandIn(p)
			if _, attempted := handRetry[p.ID]; attempted != tc.wantAttempt {
				t.Fatalf("attempted hand-in = %v, want %v", attempted, tc.wantAttempt)
			}
		})
	}
}
