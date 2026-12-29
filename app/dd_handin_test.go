package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Substitute only the external verifier and HTTP services. Exercise batch
// selection, private staging, manifest assembly and the GitHub client.
func ddHandInFixture(t *testing.T) Project {
	t.Helper()
	p := Project{ID: "dd", Template: ddTemplate, Repo: "team/dd", Branch: "main"}
	cfg.HandIn, cfg.GitHubUser, cfg.GitHubToken = "github", "helper", "fixture"
	if err := os.MkdirAll(projDir(p.ID), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ddStatePath(p.ID), []byte(`{"slug":"test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	oldTools, oldRun, oldHTTP, oldRetry := ddHandInTools, ddHandInRun, http.DefaultTransport, handRetry
	t.Cleanup(func() {
		ddHandInTools, ddHandInRun, http.DefaultTransport, handRetry = oldTools, oldRun, oldHTTP, oldRetry
	})
	handRetry = map[string]time.Time{}
	ddHandInTools = func(context.Context, Project) error { return nil }
	ddHandInRun = func(_ context.Context, _ Project, out any, args ...string) error {
		switch args[0] {
		case "verify":
			data, err := os.ReadFile(args[8])
			if err != nil || string(data) != args[6] {
				return fmt.Errorf("unexpected source for %s: %q, %v", args[6], data, err)
			}
			return json.Unmarshal([]byte(`{"matched":true}`), out)
		case "manifest":
			if err := os.WriteFile(args[6], []byte("{}"), 0600); err != nil {
				return err
			}
			return json.Unmarshal([]byte(`{"names":["one","two"]}`), out)
		}
		return fmt.Errorf("unexpected verifier command %s", args[0])
	}
	fixtureToolClient(t, func(*http.Request) (*http.Response, error) { return handInReply("{}"), nil })
	return p
}

func handInReply(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func saveDDMatch(p Project, name string) (*Piece, error) {
	pc := &Piece{Project: p.ID, Function: name, Status: "working", Source: "src/" + name + ".c"}
	withState(func() { st.Pieces = append(st.Pieces, pc) })
	stage := filepath.Join(projDir(p.ID), name+".c")
	if err := os.WriteFile(stage, []byte(name), 0600); err != nil {
		return nil, err
	}
	if err := saveAccepted(pc, map[string]string{pc.Source: stage}, []string{"best/" + name + ".c"}); err != nil {
		return nil, err
	}
	return pc, nil
}

func TestDDSubmissionUsesCapturedBytesAndActiveBranch(t *testing.T) {
	isolateShift(t)
	p := ddHandInFixture(t)
	oldProjects := projects
	projects = []Project{p}
	t.Cleanup(func() { projects = oldProjects })
	head, open := "aaaaaaaa", "[]"
	http.DefaultTransport = toolDownloadTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/repos/team/dd/commits/main":
			return handInReply(`{"sha":"` + head + `"}`), nil
		case "/repos/team/dd/pulls":
			return handInReply(open), nil
		}
		return nil, fmt.Errorf("unexpected request %s", r.URL)
	})
	var branch string
	for i, name := range []string{"one", "two"} {
		pc, err := saveDDMatch(p, name)
		if err != nil {
			t.Fatal(err)
		}
		pc.Updated = time.Now().Add(-13 * time.Hour)
		if i == 0 {
			st.Verified = nil // an older DD batch must still pass independent verification
		}
		all, files, err := captureBatch(p, os.ReadFile)
		if err != nil || len(all) != i+1 {
			t.Fatalf("captured %d pieces, error %v", len(all), err)
		}
		if i == 1 {
			run := ddHandInRun
			ddHandInRun = func(ctx context.Context, p Project, out any, args ...string) error {
				if args[0] == "verify" {
					if err := os.WriteFile(filepath.Join(acceptedDir(p.ID), "src", args[6]+".c"), []byte("replacement"), 0600); err != nil {
						return err
					}
					if err := os.WriteFile(deletedPath(p.ID), []byte("[]"), 0600); err != nil {
						return err
					}
				}
				return run(ctx, p, out, args...)
			}
		}
		sub, sending, err := ddSubmission(context.Background(), p, all, files)
		if err != nil || len(sending) != i+1 || sub.BaseCommit != head {
			t.Fatalf("batch %d: %v, %v", i, sub, err)
		}
		for _, piece := range all {
			deleted, ok := sub.Files["best/"+piece.Function+".c"]
			if !ok || deleted != nil || sub.Files[piece.Source] == nil || *sub.Files[piece.Source] != piece.Function {
				t.Fatalf("submitted different bytes or deletions for %s", piece.Function)
			}
		}
		if i == 0 {
			branch = sub.Branch
			open = `[{"head":{"user":{"login":"helper"},"ref":"` + branch + `"}}]`
			head = "bbbbbbbb"
			markSent(sending, "https://github.com/team/dd/pull/1")
		} else if sub.Branch != branch || branch == "" {
			t.Fatalf("branch changed from %q to %q", branch, sub.Branch)
		}
	}
}

func TestStartupCapsBeforePendingDDAndStandardWork(t *testing.T) {
	isolateShift(t)
	p := ddHandInFixture(t)
	pc, err := saveDDMatch(p, "one")
	if err != nil {
		t.Fatal(err)
	}
	pc.Updated = time.Now().Add(-13 * time.Hour)
	oldProjects, oldCtx, oldCap := projects, shCtx, capWorkSlice
	t.Cleanup(func() { projects, shCtx, capWorkSlice = oldProjects, oldCtx, oldCap })
	standard := Project{ID: "game", Template: "dtk", Supported: true}
	projects = []Project{p, standard}
	cfg.Projects = []ProjectChoice{{ID: standard.ID, Enabled: true, GameOK: true}}
	var capped, verified, worked atomic.Bool
	capWorkSlice = func() error {
		capped.Store(true)
		return nil
	}
	ddHandInTools = func(context.Context, Project) error {
		verified.Store(capped.Load())
		return io.ErrUnexpectedEOF
	}
	startShift(1)
	tickWithWorker(func(_ context.Context, got Project) error {
		worked.Store(got.ID == standard.ID && capped.Load())
		return nil
	})
	waitForHandIns(t)
	if !verified.Load() || !worked.Load() {
		t.Fatalf("shared limits before DD verification = %v, before standard work = %v", verified.Load(), worked.Load())
	}
}

func TestDDPoolDetachedHandInAndQueuedProjects(t *testing.T) {
	standard, other := readyHandIn(t)
	standard.Repo = "team/game"
	p := ddHandInFixture(t)
	oldProjects := projects
	projects = []Project{p, standard}
	t.Cleanup(func() { projects = oldProjects })
	startShift(1)
	upload, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var blocked sync.Once
	http.DefaultTransport = toolDownloadTransport(func(r *http.Request) (*http.Response, error) {
		path := r.URL.Path
		switch {
		case path == "/repos/team/dd/commits/main":
			return handInReply(`{"sha":"aaaaaaaa"}`), nil
		case path == "/user":
			return handInReply(`{"login":"helper"}`), nil
		case strings.HasSuffix(path, "/forks"):
			return handInReply(`{"full_name":"helper/` + strings.Split(path, "/")[3] + `"}`), nil
		case path == "/repos/helper/dd/git/trees":
			blocked.Do(func() { close(upload) })
			<-release
		case strings.HasSuffix(path, "/pulls"):
			if r.Method == "GET" {
				return handInReply("[]"), nil
			}
			return handInReply(`{"html_url":"pr","number":1}`), nil
		}
		return handInReply("{}"), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	done, saved := make(chan struct{}), make(chan struct{})
	defer func() {
		cancel()
		unblock()
		<-done
		waitForHandIns(t)
	}()
	picks := 0
	pick := func(ctx context.Context, _ Project, _ ddState, _ int, _ map[string]bool) (ddTarget, error) {
		picks++
		if picks == 1 {
			// The pool's initial scan must have finished before any saves.
			waitForHandIns(t)
			return ddTarget{Name: "one"}, nil
		}
		return ddTarget{Name: "two"}, nil
	}
	attempt := func(ctx context.Context, p Project, _ ddState, target ddTarget, _ int) error {
		if target.Name == "two" {
			select {
			case <-upload:
			case <-ctx.Done():
				return nil
			}
		}
		pc, err := saveDDMatch(p, target.Name)
		if err != nil {
			t.Error(err)
			cancel()
			return err
		}
		if target.Name == "one" {
			withState(func() { pc.Updated = time.Now().Add(-13 * time.Hour) })
		} else {
			close(saved)
			<-ctx.Done()
		}
		return nil
	}
	go func() {
		defer close(done)
		if err := runDDPool(ctx, p, ddState{}, nil, 0, pick, attempt); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-saved:
	case <-time.After(5 * time.Second):
		t.Fatal("pool did not start a submission and keep saving")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("pool cancellation waited on upload")
	}
	stopShift("Paused manually")
	tick() // an all-project scan during the blocked DD submission
	scheduleHandIns([]Project{p})
	updateMu.Lock()
	active := updateActivities
	updateMu.Unlock()
	if active != 1 || beginDesktopInstall() {
		t.Fatalf("detached upload lost its reservation, activities = %d", active)
	}
	unblock()
	waitForHandIns(t)
	if other.Status != "sent" || st.Pieces[1].Status != "sent" || st.Pieces[2].Status != "ready" {
		t.Fatalf("after queued scan: standard %s, DD %s and %s", other.Status, st.Pieces[1].Status, st.Pieces[2].Status)
	}
}
