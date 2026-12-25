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
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestDecompdecompHandInKeepsWorkFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	isolateShift(t)
	p := Project{ID: "test", Template: ddTemplate}
	defer delete(ddVerifications, p.ID)
	pc := &Piece{Project: p.ID, Function: "first", Source: "src/first.c", Status: "ready"}
	st.Pieces = []*Piece{pc}
	stage := filepath.Join(dataDir, "stage.c")
	if err := os.WriteFile(stage, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	saveAccepted(p.ID, map[string]string{pc.Source: stage}, nil)
	home, other := ddHome(p.ID), t.TempDir()
	mux := newMux()
	changeFolder := func(key string) int {
		body, _ := json.Marshal(map[string]string{key: other})
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", strings.NewReader(string(body)))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code
	}
	verified := false
	handInReady(p, func(p Project, ready []*Piece) error {
		_, _, err := ddVerifyBatch(p, ddState{Slug: "game"}, "A", ready, func(name, path string) (bool, error) {
			for _, key := range []string{"workDir", "workdir"} {
				if got := changeFolder(key); got != http.StatusConflict || ddHome(p.ID) != home {
					t.Fatalf("work folder changed during verification via %s: %d", key, got)
				}
			}
			verified = true
			return true, nil
		})
		return err
	})
	if !verified || ddVerifications[p.ID].home != home {
		t.Fatal("verification did not use the original import")
	}
	if got := changeFolder("workDir"); got != http.StatusOK || getConfig().WorkDir != other {
		t.Fatalf("work folder still blocked after hand-in: %d", got)
	}
}

func TestDecompdecompStagesPinnedSave(t *testing.T) {
	isolateShift(t)
	p := Project{ID: "test", Repo: "test/save"}
	head := strings.Repeat("a", 40)
	const header = "#define VALUE 2"
	manifest := `{"headers":{"main":"shared.h"}}`
	base := "https://raw.githubusercontent.com/test/save/" + head + "/"
	headerURL := base + "include/shared.h"
	fixtureToolClient(t, func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.String() {
		case base + "decompdecomp.json":
			body = manifest
		case headerURL:
			body = header
		default:
			t.Fatalf("unexpected save request: %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	stage := func(save string, budget int64) error {
		_, err := ddStageSave(context.Background(), p, head, save, map[string]*string{}, budget)
		return err
	}
	save := t.TempDir()
	budget := int64(len(manifest) + len(header))
	if err := stage(save, budget); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(save, "include", "shared.h")); err != nil || string(got) != header {
		t.Fatalf("wrong staged header: %q, %v", got, err)
	}
	if err := stage(t.TempDir(), budget-1); err == nil {
		t.Fatal("accepted an over-budget save")
	}
	t.Run("restored header", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("decompdecomp saves are Linux only")
		}
		from := strings.Repeat("b", 40)
		if err := os.MkdirAll(projDir(p.ID), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projDir(p.ID), "restored-shared.h"), []byte(from), 0600); err != nil {
			t.Fatal(err)
		}
		old := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = old })
		http.DefaultTransport = toolDownloadTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != "https://api.github.com/repos/test/save/contents/include/shared.h?ref="+head {
				t.Fatalf("unexpected lookup: %s", req.URL)
			}
			return &http.Response{StatusCode: 404, Status: "404 Not Found", Body: http.NoBody}, nil
		})
		headerURL = "https://raw.githubusercontent.com/test/save/" + from + "/include/shared.h"
		files := map[string]*string{}
		dir := t.TempDir()
		note, err := ddStageSave(context.Background(), p, head, dir, files, budget)
		if err != nil || !strings.Contains(note, from) {
			t.Fatalf("missing restoration note: %q, %v", note, err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "include", "shared.h"))
		if sent := files["include/shared.h"]; err != nil || string(got) != header || sent == nil || *sent != string(got) {
			t.Fatal("restored header differs between verification and submission")
		}
	})
	manifest = `{"headers":{"main":"../shared.h"}}`
	if err := stage(t.TempDir(), budget); err == nil {
		t.Fatal("accepted a header outside the save")
	}
}

func TestDecompdecompHandInCache(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	isolateShift(t)
	p := Project{ID: "test", Repo: "test/save"}
	s := ddState{Slug: "game", Commit: "local"}
	handMu.Lock()
	defer handMu.Unlock()
	defer delete(ddVerifications, p.ID)
	first := &Piece{Function: "first", Source: "src/first.c", Status: "sent"}
	next := &Piece{Function: "next", Source: "src/next.c", Status: "ready"}
	stage := filepath.Join(dataDir, "stage.c")
	save := func(pc *Piece, text string) {
		t.Helper()
		if err := os.WriteFile(stage, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		saveAccepted(p.ID, map[string]string{pc.Source: stage}, []string{"best/" + pc.Function + ".c"})
	}
	save(first, "one")
	pieces := []*Piece{first}
	check := func(head string, want ...string) {
		t.Helper()
		var calls []string
		sources, deleted, err := ddVerifyBatch(p, s, head, pieces, func(name, path string) (bool, error) {
			if !acceptedMu.TryLock() {
				t.Fatal("verification blocks saving another match")
			}
			acceptedMu.Unlock()
			if len(pieces) == 1 {
				save(next, "one") // identical bytes, different target
			}
			data, err := os.ReadFile(path)
			calls = append(calls, name+"="+string(data))
			return true, err
		})
		if err != nil || !reflect.DeepEqual(calls, want) {
			t.Fatalf("head %s verified %v, want %v, error %v", head, calls, want, err)
		}
		if len(sources) != len(pieces) || len(deleted) != len(pieces) {
			t.Fatalf("incomplete or mixed batch: %v, %v", sources, deleted)
		}
		for _, pc := range pieces {
			if sources[pc] == "" || !deleted["best/"+pc.Function+".c"] {
				t.Fatalf("missing %s from submission", pc.Function)
			}
		}
	}
	check("A", "first=one")
	pieces = append(pieces, next)
	check("A", "next=one")
	check("A")
	save(first, "two")
	check("A", "first=two")
	check("B", "first=two", "next=one")
	check("A", "first=two", "next=one")
	s.Commit = "updated local save"
	check("A", "first=two", "next=one")

	save(next, "bad")
	failure := errors.New("judge unavailable")
	_, _, err := ddVerifyBatch(p, s, "A", pieces, func(string, string) (bool, error) {
		return true, failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("verification error lost: %v", err)
	}
	sources, _, err := ddVerifyBatch(p, s, "A", pieces, func(string, string) (bool, error) {
		return false, nil
	})
	if err != nil || len(sources) != 1 || sources[first] != "two" || next.Status != "tricky" {
		t.Fatalf("mismatch was not excluded: %v, %s, %v", sources, next.Status, err)
	}
	next.Status = "ready"
	check("A", "next=bad")
	if err := os.Remove(filepath.Join(acceptedDir(p.ID), next.Source)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ddVerifyBatch(p, s, "A", pieces, nil); !os.IsNotExist(err) {
		t.Fatalf("expected a missing source error despite the cached match, got %v", err)
	}
}

func TestDecompdecompCatalogueEntryNeedsReviewedRepository(t *testing.T) {
	p, ok := ddApply(Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "welcomes", Template: "anything", SHA1: "other"})
	if !ok || p.Template != ddTemplate || p.SHA1 != ddRepos["ensapra/champions-of-norrath"] {
		t.Fatalf("reviewed save was not applied: %+v", p)
	}
	if _, ok := ddApply(Project{Repo: "somebody/else", Template: ddTemplate}); ok {
		t.Fatal("an unreviewed repository must not get this adapter")
	}
	if projectAvailable(Project{Repo: "somebody/else", Template: ddTemplate, Supported: true}) {
		t.Fatal("a catalogue entry must not enable the adapter by itself")
	}
	if p, _ := ddApply(Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "unknown"}); p.Supported {
		t.Fatal("unconfirmed AI policy must stay unsupported")
	}
}

func TestClaudeIsolationUsesOnlyFlagsTheCLIHas(t *testing.T) {
	got := isolationFlags("  --safe-mode                 Start\n  --setting-sources <s>  x\n")
	want := []string{"--safe-mode", "--setting-sources", ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

// The helper's replies are decoded into structs: a flag must not share a name with a count.
func TestDecompdecompReplyKeysDoNotClash(t *testing.T) {
	var rec struct {
		Done bool `json:"done"`
		ddTotals
	}
	if err := json.Unmarshal([]byte(`{"done":true,"total":3,"matched":2,"open":1,"total_bytes":8,"matched_bytes":4}`), &rec); err != nil {
		t.Fatal(err)
	}
	if !rec.Done || rec.Matched != 2 {
		t.Fatalf("%+v", rec)
	}
}

// The AI controls its own folder, so the check service must never follow a link out of it.
func TestCheckServiceRefusesLinks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	work, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	check := filepath.Join(work, ".check")
	if err := os.Mkdir(check, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(check, "request")); err != nil {
		t.Fatal(err)
	}
	if token, ok := takeCheckRequest(work); ok {
		t.Fatalf("followed a linked request: %q", token)
	}
	if err := os.Symlink(secret, filepath.Join(check, "response")); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckResponse(work, "answer"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(secret); string(got) != "keep me" {
		t.Fatalf("wrote through a link: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(check, "response")); string(got) != "answer" {
		t.Fatalf("response: %q", got)
	}
	if err := os.Rename(check, check+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, check); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckResponse(work, "answer"); err == nil {
		t.Fatal("wrote into a linked check folder")
	}
}

func TestSandboxNeverReadsMoreThanTheCLIPackage(t *testing.T) {
	if got := cliPackage(filepath.FromSlash("/usr/bin/codex")); got != filepath.FromSlash("/usr/bin/codex") {
		t.Fatalf("system install: %s", got)
	}
	in := filepath.FromSlash("/opt/npm/lib/node_modules/@openai/codex/bin/codex.js")
	if got := cliPackage(in); got != filepath.FromSlash("/opt/npm/lib/node_modules/@openai") {
		t.Fatalf("npm install: %s", got)
	}
}
