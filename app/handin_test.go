package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
	previous := &Piece{Project: p.ID, Status: "working", Source: "previous.c"}
	st.Pieces = []*Piece{previous}
	if err := saveAccepted(previous, map[string]string{previous.Source: source}, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(p.ID), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	previous.Updated = time.Now().Add(-13 * time.Hour)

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
		updateMu.Lock()
		defer updateMu.Unlock()
		if updateActivities != 0 {
			t.Errorf("finished hand-in leaked %d activities", updateActivities)
		}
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
			pc := &Piece{Project: got.ID, Status: "working", Source: "match.c"}
			withState(func() { st.Pieces = append(st.Pieces, pc) })
			if err := saveAccepted(pc, map[string]string{pc.Source: source}, nil); err != nil {
				t.Error(err)
			}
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

	// The worker has exited and the shift is paused. Only the detached
	// upload can still be keeping the work folder and updater reserved.
	stopShift("Paused manually")
	updateMu.Lock()
	active := updateActivities
	updateMu.Unlock()
	if active != 1 {
		t.Fatalf("blocked hand-in has %d activities, want 1", active)
	}
	// In Docker the endpoint rejects installation before reaching this gate.
	if beginDesktopInstall() {
		t.Fatal("desktop installation started during detached hand-in")
	}
	change, _ := json.Marshal(map[string]string{"workDir": t.TempDir()})
	for path, body := range map[string]string{"/api/config": string(change), "/api/update/install": "{}"} {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, strings.NewReader(body))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		if w.Code != http.StatusConflict || getConfig().WorkDir != dataDir {
			t.Fatalf("%s during detached hand-in: %d, %s", path, w.Code, w.Body.String())
		}
	}
}

func readyHandIn(t *testing.T) (Project, *Piece) {
	t.Helper()
	isolateShift(t)
	cfg.HandIn, cfg.RelayURL = "bot", "https://relay.invalid"
	p := Project{ID: "game", Template: "dtk"}
	pc := &Piece{Project: p.ID, Status: "working", Source: "match.c", Pretty: "first"}
	st.Pieces = []*Piece{pc}
	if err := os.MkdirAll(acceptedDir(p.ID), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(p.ID), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dataDir, pc.Source)
	if err := os.WriteFile(source, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveAccepted(pc, map[string]string{pc.Source: source}, nil); err != nil {
		t.Fatal(err)
	}
	pc.Updated = time.Now().Add(-13 * time.Hour)
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	return p, pc
}

func TestHandInCapturesFilesAndPiecesTogether(t *testing.T) {
	p, first := readyHandIn(t)
	next := &Piece{Project: p.ID, Status: "working", Source: first.Source, Pretty: "second"}
	st.Pieces = append(st.Pieces, next)
	source := filepath.Join(dataDir, "next.c")
	if err := os.WriteFile(source, []byte("first and second"), 0600); err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Files map[string][]byte
		Body  string
	}
	http.DefaultTransport = toolDownloadTransport(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"prUrl":"pr"}`))}, nil
	})

	// Stop the scan at piece selection. The save lock must already be held
	// here, before either the ready list or the file contents are copied.
	stMu.Lock()
	done := make(chan error, 1)
	reading, resume := make(chan struct{}), make(chan struct{})
	go func() {
		done <- handIn(p, func(path string) ([]byte, error) {
			if filepath.Base(path) == first.Source {
				close(reading)
				<-resume
			}
			return os.ReadFile(path)
		})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for acceptedMu.TryLock() {
		acceptedMu.Unlock()
		if time.Now().After(deadline) {
			stMu.Unlock()
			close(resume)
			<-done
			t.Fatal("piece selection did not reserve the overlay")
		}
		runtime.Gosched()
	}
	stMu.Unlock()
	// Selection is complete. Attempt to publish the next version of the
	// same source before the scan reads its bytes.
	select {
	case <-reading:
	case err := <-done:
		t.Fatalf("hand-in ended before reading the source: %v", err)
	}
	if acceptedMu.TryLock() {
		acceptedMu.Unlock()
		t.Error("save lock released before copying the source")
	}
	close(resume)
	if err := saveAccepted(next, map[string]string{next.Source: source}, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if string(sent.Files[first.Source]) != "first" || !strings.Contains(sent.Body, first.Pretty) || strings.Contains(sent.Body, next.Pretty) {
		t.Fatalf("inconsistent submission: %+v", sent)
	}
	if first.Status != "sent" || next.Status != "ready" {
		t.Fatalf("piece statuses = %s, %s", first.Status, next.Status)
	}
}

func TestHandInRejectsIncompleteSnapshot(t *testing.T) {
	p, pc := readyHandIn(t)
	http.DefaultTransport = toolDownloadTransport(func(r *http.Request) (*http.Response, error) {
		t.Error("attempted to upload an incomplete overlay")
		return nil, io.ErrUnexpectedEOF
	})
	err := handIn(p, func(path string) ([]byte, error) {
		if filepath.Base(path) == pc.Source {
			return []byte("partial"), io.ErrUnexpectedEOF
		}
		return os.ReadFile(path)
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) || pc.Status != "ready" {
		t.Fatalf("partial read: status %s, error %v", pc.Status, err)
	}
	if err := os.WriteFile(deletedPath(p.ID), []byte(`["incomplete.c"`), 0600); err != nil {
		t.Fatal(err)
	}
	handMu.Lock()
	defer handMu.Unlock()
	oldRetry := handRetry
	defer func() { handRetry = oldRetry }()
	handRetry = map[string]time.Time{}
	maybeHandIn(p)
	if !handRetry[p.ID].After(time.Now()) || pc.Status != "ready" {
		t.Fatal("incomplete deletion list did not leave the batch ready for retry")
	}
	if err := os.Rename(acceptedDir(p.ID), acceptedDir(p.ID)+".away"); err != nil {
		t.Fatal(err)
	}
	if err := handIn(p, os.ReadFile); !errors.Is(err, os.ErrNotExist) || pc.Status != "ready" {
		t.Fatalf("missing overlay: status %s, error %v", pc.Status, err)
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

func TestFailedSavePreservesReadyBatch(t *testing.T) {
	for _, failure := range []string{"missing staged file", "write conflict", "state write"} {
		t.Run(failure, func(t *testing.T) {
			p, first := readyHandIn(t)
			next := &Piece{Project: p.ID, Source: "new.c", Status: "working"}
			st.Pieces = append(st.Pieces, next)
			stage := filepath.Join(dataDir, "stage.c")
			if err := os.WriteFile(stage, []byte("new"), 0600); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{first.Source: stage, next.Source: stage}
			switch failure {
			case "missing staged file":
				files[next.Source] = stage + ".missing"
			case "write conflict":
				// One of these writes must fail regardless of map order.
				files[next.Source+"/child.c"] = stage
			case "state write":
				if err := os.Mkdir(filepath.Join(dataDir, "state.json.tmp"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := saveAccepted(next, files, []string{"removed.c"}); err == nil {
				t.Fatal("incomplete save succeeded")
			}
			pieces, snapshot, err := captureBatch(p, os.ReadFile)
			if err != nil || len(pieces) != 1 || pieces[0] != first || next.Status != "tricky" ||
				len(snapshot) != 1 || snapshot[first.Source] == nil || *snapshot[first.Source] != "first" {
				t.Fatalf("previous batch changed after failure: %v, %v, %v", pieces, snapshot, err)
			}
		})
	}
}

func TestHandInRejectsUnverifiedChanges(t *testing.T) {
	for _, tc := range []struct{ path, data string }{
		{"disc.iso", "private"}, {"other.c", "unverified"}, {"match.c", "replacement"},
		{".deleted.json", `["../outside.c"]`}, {".deleted.json", `["other.c"]`},
		{".deleted.json", `["match.c"]`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			p, pc := readyHandIn(t)
			cfg.HandIn, cfg.GitHubToken = "github", "fixture"
			http.DefaultTransport = toolDownloadTransport(func(*http.Request) (*http.Response, error) {
				t.Error("unverified work reached GitHub")
				return nil, io.ErrUnexpectedEOF
			})
			if err := os.WriteFile(filepath.Join(acceptedDir(p.ID), tc.path), []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := handIn(p, os.ReadFile); err == nil || pc.Status != "ready" {
				t.Fatalf("unexpected change accepted: %v, %s", err, pc.Status)
			}
		})
	}
}

func TestStandardBatchWithoutVerificationRecordStaysLocal(t *testing.T) {
	p, pc := readyHandIn(t)
	st.Verified = nil
	if _, _, err := captureBatch(p, os.ReadFile); err == nil || pc.Status != "ready" {
		t.Fatal("a source name alone cannot authenticate an older standard batch")
	}
}

func TestResetDuringWorkerPreparation(t *testing.T) {
	p, pc := readyHandIn(t)
	finishPiece(pc, "accepted", 100, "")
	oldProjects, oldCtx := projects, shCtx
	t.Cleanup(func() { projects, shCtx = oldProjects, oldCtx })
	p.Supported = true
	projects = []Project{p}
	cfg.Projects = []ProjectChoice{{ID: p.ID, Enabled: true, GameOK: true}}
	startShift(1)
	preparing, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tickWithWorker(func(context.Context, Project) error {
			close(preparing)
			<-resume
			return nil
		})
	}()
	select {
	case <-preparing:
	case <-done:
		t.Fatal("worker did not enter preparation")
	}
	resetAfterPR(p.ID)
	if !fileExists(manifestPath(p.ID)) || !fileExists(filepath.Join(acceptedDir(p.ID), pc.Source)) {
		t.Error("cleanup removed the baseline before a piece was registered")
	}
	close(resume)
	<-done
	waitForHandIns(t)
	if fileExists(manifestPath(p.ID)) || fileExists(acceptedDir(p.ID)) {
		t.Fatal("deferred cleanup did not run when preparation ended")
	}
}

func waitForHandIns(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		scanMu.Lock()
		idle := pendingScans == nil
		scanMu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("hand-in queue did not drain")
		}
		runtime.Gosched()
	}
}

func TestVerifiedOverlaySurvivesRestart(t *testing.T) {
	p, first := readyHandIn(t)
	next := &Piece{Project: p.ID, Status: "working", Source: "other.c"}
	st.Pieces = append(st.Pieces, next)
	source := filepath.Join(dataDir, first.Source)
	if err := saveAccepted(next, map[string]string{next.Source: source, "src/helper.h": source, "configure.py": source}, []string{first.Source}); err != nil {
		t.Fatal(err)
	}
	loadState()
	pieces, files, err := captureBatch(p, os.ReadFile)
	if err != nil || len(pieces) != 2 || len(files) != 4 {
		t.Fatalf("after restart: pieces %d, files %v, error %v", len(pieces), files, err)
	}
	for _, rel := range []string{next.Source, "src/helper.h", "configure.py"} {
		if files[rel] == nil || *files[rel] != "first" {
			t.Fatalf("missing verified change %s", rel)
		}
	}
	if content, ok := files[first.Source]; !ok || content != nil || fileExists(filepath.Join(acceptedDir(p.ID), first.Source)) {
		t.Fatal("expected a recorded deletion")
	}
	if err := os.Remove(deletedPath(p.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := captureBatch(p, os.ReadFile); err == nil {
		t.Fatal("missing deletion silently dropped from batch")
	}
}
