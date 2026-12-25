package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/sparecycles/sparecycles/internal/ghpr"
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
		_, _, err := ddVerifyBatch(p, ddState{Slug: "game"}, "A", ready, ddSourceLimit, func(name, path string) (bool, error) {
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
	var units []string
	for i := 0; i < 129; i++ {
		units = append(units, fmt.Sprintf(`"unit%d":"shared.h"`, i))
	}
	manifest = `{"headers":{` + strings.Join(units, ",") + `}}`
	if err := stage(t.TempDir(), 1<<20); err == nil {
		t.Fatal("accepted more than 128 mappings to one header")
	}
}

func TestDecompdecompSubmissionRefreshesOnePR(t *testing.T) {
	isolateShift(t)
	cfg.GitHubUser = "me"
	p := Project{ID: "test", Repo: "test/save", Branch: "main", Template: ddTemplate}
	defer delete(ddVerifications, p.ID)
	firstHead, nextHead := strings.Repeat("a", 40), strings.Repeat("b", 40)
	head := firstHead
	piece := func(name string) *Piece {
		pc := &Piece{Project: p.ID, Function: name, Source: "src/" + name + ".c", Status: "ready", Size: 32}
		stage := filepath.Join(dataDir, "stage.c")
		if err := os.WriteFile(stage, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		saveAccepted(p.ID, map[string]string{pc.Source: stage}, nil)
		st.Pieces = append(st.Pieces, pc)
		return pc
	}
	first, obsolete := piece("first"), piece("obsolete")
	state, _ := json.Marshal(ddState{Slug: "game", Commit: head})
	if err := os.WriteFile(ddStatePath(p.ID), state, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(p.ID), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	const manifest = `{"headers":{}}`
	const pr = `{"html_url":"https://github.com/test/save/pull/7","number":7}`
	var opened, updated int
	var branch string
	transport := toolDownloadTransport(func(req *http.Request) (*http.Response, error) {
		status, response := 200, "{}"
		switch path := req.URL.Path; {
		case path == "/repos/test/save/commits/main":
			response = fmt.Sprintf(`{"sha":%q}`, head)
		case path == "/test/save/"+head+"/decompdecomp.json":
			response = manifest
		case path == "/user":
			response = `{"login":"me"}`
		case path == "/repos/test/save/forks":
			response = `{"full_name":"me/save"}`
		case path == "/repos/me/save", path == "/repos/me/save/merge-upstream":
		case strings.Contains(path, "/git/ref/heads/"):
			if branch == "" {
				status = 404
			} else if path == "/repos/me/save/git/ref/heads/"+branch {
				response = `{"object":{"sha":"previous"}}`
			} else {
				t.Fatalf("second branch requested: %s", path)
			}
		case path == "/repos/me/save/git/commits/"+head:
			response = `{"tree":{"sha":"upstream-tree"}}`
		case path == "/repos/me/save/git/trees":
			var tree struct {
				Base string `json:"base_tree"`
				Tree []struct{ Path string }
			}
			if err := json.NewDecoder(req.Body).Decode(&tree); err != nil || tree.Base != "upstream-tree" {
				t.Fatalf("wrong base tree: %+v %v", tree, err)
			}
			for _, file := range tree.Tree {
				if head == nextHead && file.Path == obsolete.Source {
					t.Fatal("obsolete source survived the refresh")
				}
			}
		case path == "/repos/me/save/git/commits", path == "/repos/me/save/git/blobs":
			response = `{"sha":"commit"}`
		case path == "/repos/me/save/git/refs":
			var ref struct{ Ref string }
			if err := json.NewDecoder(req.Body).Decode(&ref); err != nil || branch != "" {
				t.Fatalf("unexpected branch creation: %v", err)
			}
			branch = strings.TrimPrefix(ref.Ref, "refs/heads/")
		case path == "/repos/me/save/git/refs/heads/"+branch && req.Method == "PATCH":
		case path == "/repos/test/save/pulls" && req.Method == "GET":
			response = "[]"
			if opened > 0 && req.URL.Query().Get("head") == "me:"+branch {
				response = "[" + pr + "]"
			}
		case path == "/repos/test/save/pulls" && req.Method == "POST":
			opened++
			response = pr
		case path == "/repos/test/save/pulls/7" && req.Method == "GET":
			response = fmt.Sprintf(`{"state":"open","head":{"label":"me:%s"}}`, branch)
		case path == "/repos/test/save/pulls/7" && req.Method == "PATCH":
			updated++
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	fixtureToolClient(t, transport)
	old := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = old })
	var calls []string
	run := func(_ context.Context, _ Project, out any, args ...string) error {
		flags := map[string]string{}
		for i := 1; i < len(args); i += 2 {
			flags[args[i]] = args[i+1]
		}
		if args[0] == "verify-save" {
			name := flags["--name"]
			data, err := os.ReadFile(flags["--source"])
			if err != nil || string(data) != name {
				t.Fatalf("unexpected source %q: %v", data, err)
			}
			calls = append(calls, name)
			match := name != "obsolete" || head == firstHead
			return json.Unmarshal([]byte(fmt.Sprintf(`{"matched":%t}`, match)), out)
		}
		nb, err := os.ReadFile(flags["--names"])
		var names map[string]int
		if err != nil || json.Unmarshal(nb, &names) != nil || args[0] != "manifest" {
			t.Fatalf("unexpected manifest request: %v %v", args, err)
		}
		remaining, err := strconv.Atoi(flags["--budget"])
		if err != nil || remaining != 4096-len(manifest)-len(nb) {
			t.Fatalf("wrong output allowance: %d", remaining)
		}
		var todo []string
		for name := range names {
			todo = append(todo, name)
		}
		if err := os.WriteFile(flags["--out"], nb, 0600); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string][]string{"names": todo})
		return json.Unmarshal(b, out)
	}
	ready := []*Piece{first, obsolete}
	budget := int64(len(manifest))
	available := func(string) int64 { return budget }
	if _, _, err := ddBuildSubmission(context.Background(), p, ready, available, run); err == nil || !strings.Contains(err.Error(), "disk limit") || len(calls) != 0 {
		t.Fatalf("staging consumed the budget but verification proceeded: %v %v", calls, err)
	}
	budget = 4096
	submit := func(want ...string) {
		t.Helper()
		calls = nil
		sub, sending, err := ddBuildSubmission(context.Background(), p, ready, available, run)
		if err != nil || sub.BaseCommit != head || !reflect.DeepEqual(calls, want) || len(sending) != 2 {
			t.Fatalf("batch checked %v, sent %v on %s: %v", calls, sending, sub.BaseCommit, err)
		}
		result, err := (&ghpr.Client{HTTP: httpc}).Submit(sub)
		if err != nil || result.PRNumber != 7 {
			t.Fatalf("submission: %+v %v", result, err)
		}
		markSent(sending, result.PRURL)
	}
	submit("first", "obsolete")
	if branch != "decompquest/me" {
		t.Fatalf("expected a stable branch, got %s", branch)
	}
	head, ready = nextHead, []*Piece{piece("next")}
	submit("next", "first", "obsolete")
	if opened != 1 || updated != 1 || obsolete.Status != "tricky" || first.Status != "sent" || fileExists(manifestPath(p.ID)) {
		t.Fatalf("opened %d updated %d first %s obsolete %s, expected a pending refresh", opened, updated, first.Status, obsolete.Status)
	}
	branch += "-" + firstHead[:8]
	if got, err := ddBranch(p, "me", first.PRURL); err != nil || got != branch {
		t.Fatalf("did not keep the legacy branch %s: %s %v", branch, got, err)
	}
	branch = "main"
	if _, err := ddBranch(p, "me", first.PRURL); err == nil {
		t.Fatal("accepted an unrelated branch")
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
		sources, deleted, err := ddVerifyBatch(p, s, head, pieces, ddSourceLimit, func(name, path string) (bool, error) {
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
	_, _, err := ddVerifyBatch(p, s, "A", pieces, ddSourceLimit, func(string, string) (bool, error) {
		return true, failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("verification error lost: %v", err)
	}
	sources, _, err := ddVerifyBatch(p, s, "A", pieces, ddSourceLimit, func(string, string) (bool, error) {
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
	if _, _, err := ddVerifyBatch(p, s, "A", pieces, ddSourceLimit, nil); !os.IsNotExist(err) {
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
