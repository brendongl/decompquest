package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sparecycles/sparecycles/registry"
)

// fakeGitHub is a small in-memory GitHub. Nothing in these tests talks to the real one.
type fakeGitHub struct {
	t       *testing.T
	mu      sync.Mutex
	login   string
	pulls   []*fakePull
	next    int
	blobs   map[string]string // blob name -> content
	tree    map[string]any    // path -> blob name or nil, from the last tree
	branch  string
	compare []string            // files changed upstream since our base
	stands  string              // how the compared commit stands to the other: "ahead", "behind"...
	commits []map[string]any    // later commits upstream
	content map[string]string   // "path@sha" -> blob name
	writes  []string            // every request that is not a GET
	calls   int                 // every request
	saved   int                 // answered with 304
	limit   bool                // answer everything with a rate limit
	before  func(f *fakeGitHub) // runs once, right before our pull request is created
	issues  []map[string]any
	noList  bool                // the issues list cannot be read
	refuse  int                 // answer to a new pull request, instead of opening it
	atRef   func(f *fakeGitHub) // runs once, when our branch is created
	hide    int                 // leave the newest pull request out of this many lists
}

type fakePull struct {
	Number  int
	User    string
	Branch  string
	Body    string
	State   string
	Merged  bool
	Files   []string
	Reviews []string
}

func (f *fakeGitHub) open(user, branch, body string, files ...string) *fakePull {
	f.next++
	p := &fakePull{Number: f.next, User: user, Branch: branch, Body: body, State: "open", Files: files}
	f.pulls = append(f.pulls, p)
	return p
}

func (f *fakeGitHub) find(n int) *fakePull {
	for _, p := range f.pulls {
		if p.Number == n {
			return p
		}
	}
	return nil
}

func (p *fakePull) json() map[string]any {
	return map[string]any{"number": p.Number, "html_url": fmt.Sprintf("https://github.com/them/game/pull/%d", p.Number), "body": p.Body,
		"state": p.State, "merged": p.Merged, "user": map[string]any{"login": p.User},
		"head": map[string]any{"ref": p.Branch, "sha": fmt.Sprintf("head%d", p.Number), "repo": map[string]any{"full_name": p.User + "/game"}}}
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.limit {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(20*time.Minute).Unix(), 10))
		w.WriteHeader(403)
		return
	}
	var in map[string]any
	if r.Method != "GET" {
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
	}
	send := func(v any) {
		b, _ := json.Marshal(v)
		if r.Method == "GET" {
			tag := `"` + gitBlob(string(b)) + `"`
			w.Header().Set("ETag", tag)
			if r.Header.Get("If-None-Match") == tag {
				f.saved++
				w.WriteHeader(304)
				return
			}
		}
		_, _ = w.Write(b)
	}
	p := strings.TrimPrefix(r.URL.Path, "/repos/them/game/")
	mine := strings.TrimPrefix(r.URL.Path, "/repos/"+f.login+"/game/")
	var n int
	switch {
	case r.URL.Path == "/user":
		send(map[string]any{"login": f.login})
	case r.Method == "POST" && p == "forks":
		send(map[string]any{"full_name": f.login + "/game"})
	case r.URL.Path == "/repos/"+f.login+"/game", mine == "merge-upstream":
		send(map[string]any{})
	case r.Method == "GET" && strings.HasPrefix(mine, "git/ref/heads/"), r.Method == "GET" && strings.HasPrefix(mine, "contents/missing"):
		w.WriteHeader(404)
	case r.Method == "GET" && strings.HasPrefix(mine, "git/commits/"):
		send(map[string]any{"tree": map[string]any{"sha": "basetree"}})
	case r.Method == "GET" && strings.HasPrefix(mine, "contents/"):
		send(map[string]any{})
	case r.Method == "POST" && mine == "git/blobs":
		text, _ := base64.StdEncoding.DecodeString(in["content"].(string))
		sha := gitBlob(string(text))
		f.blobs[sha] = string(text)
		send(map[string]any{"sha": sha})
	case r.Method == "POST" && mine == "git/trees":
		f.tree = map[string]any{}
		for _, x := range in["tree"].([]any) {
			e := x.(map[string]any)
			f.tree[e["path"].(string)] = e["sha"]
		}
		send(map[string]any{"sha": "tree"})
	case r.Method == "POST" && mine == "git/commits":
		send(map[string]any{"sha": "commit"})
	case r.Method == "POST" && mine == "git/refs":
		f.branch = strings.TrimPrefix(in["ref"].(string), "refs/heads/")
		if f.atRef != nil {
			f.atRef(f)
			f.atRef = nil
		}
		send(map[string]any{})
	case r.Method == "DELETE" && strings.HasPrefix(mine, "git/refs/heads/"):
		w.WriteHeader(204)
	case r.Method == "GET" && p == "pulls":
		list := []any{}
		for i, x := range f.pulls {
			if x.State != "open" || (r.URL.Query().Get("head") != "" && r.URL.Query().Get("head") != x.User+":"+x.Branch) {
				continue
			}
			if i == len(f.pulls)-1 && f.hide > 0 {
				f.hide--
				continue
			}
			list = append(list, x.json())
		}
		send(list)
	case r.Method == "POST" && p == "pulls":
		if f.before != nil {
			f.before(f)
			f.before = nil
		}
		if f.refuse != 0 {
			w.WriteHeader(f.refuse)
			return
		}
		var files []string
		for path := range f.tree {
			files = append(files, path)
		}
		x := f.open(f.login, strings.TrimPrefix(in["head"].(string), f.login+":"), in["body"].(string), files...)
		send(x.json())
	case r.Method == "PATCH" && strings.HasPrefix(p, "pulls/"):
		fmt.Sscanf(p, "pulls/%d", &n)
		f.find(n).State = in["state"].(string)
		send(map[string]any{})
	case strings.HasSuffix(p, "/files"):
		fmt.Sscanf(p, "pulls/%d", &n)
		list := []any{}
		for _, x := range f.find(n).Files {
			list = append(list, map[string]any{"filename": x})
		}
		send(list)
	case strings.HasSuffix(p, "/reviews"):
		fmt.Sscanf(p, "pulls/%d", &n)
		list := []any{}
		for _, x := range f.find(n).Reviews {
			list = append(list, map[string]any{"state": x, "user": map[string]any{"login": "boss"}})
		}
		send(list)
	case strings.HasPrefix(p, "pulls/"):
		fmt.Sscanf(p, "pulls/%d", &n)
		send(f.find(n).json())
	case strings.HasPrefix(p, "compare/"):
		list := []any{}
		for _, x := range f.compare {
			list = append(list, map[string]any{"filename": x})
		}
		send(map[string]any{"files": list, "status": f.stands})
	case p == "issues":
		if f.noList {
			w.WriteHeader(502)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from := min(max(page-1, 0)*100, len(f.issues))
		send(append([]map[string]any{}, f.issues[from:min(from+100, len(f.issues))]...))
	case p == "commits":
		send(f.commits)
	case strings.HasPrefix(p, "contents/"):
		sha, ok := f.content[strings.TrimPrefix(p, "contents/")+"@"+r.URL.Query().Get("ref")]
		if !ok {
			w.WriteHeader(404)
			return
		}
		send(map[string]any{"sha": sha})
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(500)
	}
}

const testRules = `{"schema":1,"projects":[{"id":"game","repo":"them/game","consent":"agreed","consentUrl":"https://github.com/them/game/issues/1","maxOpen":%d,"batch":%d%s}]}`

type handInFixture struct {
	*fakeGitHub
	p     Project
	rules string // served as the repository's launch.json; "" = the server fails
}

func (f *handInFixture) setRules(maxOpen, batch int, extra string) {
	f.rules = fmt.Sprintf(testRules, maxOpen, batch, extra)
	polMu.Lock()
	pol, polSeen, polTried = nil, time.Time{}, time.Time{}
	polMu.Unlock()
	_ = os.Remove(launchPolicyPath())
	_ = refreshPolicy()
}

// setupHandIn: a signed-in user who said yes, a project whose team agreed, and a fake GitHub.
func setupHandIn(t *testing.T) *handInFixture {
	t.Helper()
	isolateShift(t)
	// The queue's stand-in builds use an already prepared base environment.
	for _, path := range []string{venvBin("python"), venvBin("ninja"), filepath.Join(toolsDir(), "venv", "Lib", "site-packages", "certifi", "cacert.pem")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &handInFixture{fakeGitHub: &fakeGitHub{t: t, login: "me", next: 100, blobs: map[string]string{}, content: map[string]string{}}}
	api := httptest.NewServer(f.fakeGitHub)
	raw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.rules == "" || r.URL.Path != "/registry/launch.json" {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(f.rules))
	}))
	oldAPI, oldReg, oldOff, oldGap, oldProjects := githubAPIBase, registryURL, disableHandIn, settleGap, allProjects()
	githubAPIBase, registryURL, disableHandIn, settleGap = api.URL, raw.URL+"/registry/projects.json", false, time.Millisecond
	f.p = Project{ID: "game", Game: "Test Game", Repo: "them/game", Branch: "main", Pin: "fedcba9876543210fedcba9876543210fedcba98"}
	projMu.Lock()
	projects = []Project{f.p}
	projMu.Unlock()
	reset := func() {
		teamSeen = map[string]teamAnswer{}
		openSeen, openFail = map[string]openWork{}, map[string]time.Time{}
		handWait, pieceWait, handRetry, landedAt = map[string]*waitError{}, map[string]map[string]string{}, map[string]time.Time{}, map[string]time.Time{}
		pol, polSeen, polTried = nil, time.Time{}, time.Time{}
	}
	reset()
	t.Cleanup(func() {
		api.Close()
		raw.Close()
		githubAPIBase, registryURL, disableHandIn, settleGap = oldAPI, oldReg, oldOff, oldGap
		projMu.Lock()
		projects = oldProjects
		projMu.Unlock()
		reset()
	})
	cfg.GitHubToken, cfg.GitHubUser = "token", "me"
	st.Tried, st.ProjectPct, st.ProjectCode = map[string]int{}, map[string]float64{}, map[string]float64{}
	if err := os.MkdirAll(projDir("game"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath("game"), []byte(`{"__commit":"0123456789abcdef"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f.setRules(3, 1, "")
	if err := approveHandIn("game", "them/game", "me"); err != nil {
		t.Fatal(err)
	}
	return f
}

// verified adds one finished piece the way the worker does.
func (f *handInFixture) verified(fn, file, text string) *Piece {
	f.t.Helper()
	pc := &Piece{ID: "p-" + fn, Project: "game", Unit: "u", Function: fn, Pretty: fn, Source: file, Title: fn, Status: "working", Started: time.Now()}
	withState(func() { st.Pieces = append(st.Pieces, pc) })
	from := filepath.Join(f.t.TempDir(), "x")
	if err := os.WriteFile(from, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
	saveAccepted("game", map[string]string{file: from}, nil)
	finishPiece(pc, "ready", 100, "Perfect match, ready to hand in")
	return pc
}

func (f *handInFixture) tick() *waitError {
	waitMu.Lock()
	delete(handRetry, "game")
	waitMu.Unlock()
	maybeHandIn(f.p)
	waitMu.Lock()
	defer waitMu.Unlock()
	return handWait["game"]
}

func (f *handInFixture) created() (n int) {
	for _, w := range f.writes {
		if w == "POST /repos/them/game/pulls" {
			n++
		}
	}
	return n
}

func wantWait(t *testing.T, w *waitError, code, text string) {
	t.Helper()
	if w == nil || w.Code != code || !strings.Contains(w.Text, text) {
		t.Fatalf("waiting state is %+v; want %s with %q", w, code, text)
	}
}

func TestHandInSendsVerifiedPieceWithMarker(t *testing.T) {
	f := setupHandIn(t)
	pc := f.verified("fn_1", "src/a.c", "int a;\n")
	if w := f.tick(); w != nil {
		t.Fatalf("still waiting: %+v", w)
	}
	if pc.Status != "sent" || pc.PRURL != "https://github.com/them/game/pull/101" || !pc.Settled {
		t.Fatalf("piece after sending: %+v", pc)
	}
	pull := f.find(101)
	if !strings.HasPrefix(pull.Branch, "decompquest/me-") || !strings.Contains(pull.Body, handInMarker) || !strings.Contains(pull.Body, "**@me**") {
		t.Fatalf("pull request is not recognisable: %+v", pull)
	}
	if f.blobs[pc.Blob] != "int a;\n" {
		t.Fatal("the sent file is not the verified file")
	}
}

// Each of these alone must keep the work here without a single write to GitHub.
func TestHandInNeverSendsWithoutEveryPermission(t *testing.T) {
	cases := map[string]struct {
		change func(f *handInFixture)
		code   string
	}{
		"team has not agreed": {func(f *handInFixture) {
			f.setRules(3, 1, "")
			f.rules = strings.Replace(strings.Replace(f.rules, `"agreed"`, `"none"`, 1), `"consentUrl":"https://github.com/them/game/issues/1",`, "", 1)
			polSeen, polTried = time.Time{}, time.Time{}
			if err := refreshPolicy(); err != nil {
				f.t.Fatal(err)
			}
		}, "consent"},
		"agreement is for another repository": {func(f *handInFixture) {
			f.p.Repo = "stranger/game"
			projects[0].Repo = "stranger/game"
		}, "consent"},
		"team paused":            {func(f *handInFixture) { f.setRules(3, 1, `,"paused":true,"pauseReason":"busy with a release"`) }, "paused"},
		"user never answered":    {func(f *handInFixture) { _ = os.Remove(choicePath()) }, "ask"},
		"user keeps it here":     {func(f *handInFixture) { _ = keepHandInHere("game") }, "kept"},
		"other GitHub account":   {func(f *handInFixture) { cfg.GitHubUser = "somebody" }, "ask"},
		"signed out":             {func(f *handInFixture) { cfg.GitHubToken = "" }, "signin"},
		"rules cannot be read":   {func(f *handInFixture) { f.rules = ""; polSeen, polTried = time.Now().Add(-2*time.Hour), time.Time{} }, "check"},
		"GitHub asks for a rest": {func(f *handInFixture) { f.limit = true }, "check"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := setupHandIn(t)
			pc := f.verified("fn_1", "src/a.c", "int a;\n")
			c.change(f)
			if w := f.tick(); w == nil || w.Code != c.code {
				t.Fatalf("waiting state %+v, want %s", w, c.code)
			}
			if len(f.writes) != 0 || pc.Status != "ready" {
				t.Fatalf("writes %v, piece %s", f.writes, pc.Status)
			}
		})
	}
}

func TestSettingsPatchCannotAnswerForTheUser(t *testing.T) {
	f := setupHandIn(t)
	_ = os.Remove(choicePath())
	f.verified("fn_1", "src/a.c", "int a;\n")
	r := httptest.NewRequest("POST", "http://127.0.0.1/api/config", strings.NewReader(`{"handIn":"github","yes":{"game":{"repo":"them/game","user":"me"}}}`))
	r.Host, r.RemoteAddr = "127.0.0.1", "127.0.0.1:1"
	r.Header.Set("X-SC", "1")
	newMux().ServeHTTP(httptest.NewRecorder(), r)
	wantWait(t, f.tick(), "ask", "Nothing leaves this computer")
	if len(f.writes) != 0 {
		t.Fatalf("writes %v", f.writes)
	}
}

func TestCeilingWaitsThenSendsByItself(t *testing.T) {
	f := setupHandIn(t)
	f.open("ann", "decompquest/ann-1", "", "src/x.c")
	f.open("bob", "work", "text "+handInMarker, "src/y.c")
	third := f.open("cat", "sparecycles/cat", "", "src/z.c")
	f.open("dan", "his-own-idea", "", "src/w.c") // not DecompQuest: does not count
	pc := f.verified("fn_1", "src/a.c", "int a;\n")
	wantWait(t, f.tick(), "full", "3 of 3 DecompQuest pull requests are open for this game")
	if f.created() != 0 {
		t.Fatal("sent past the ceiling")
	}
	third.State = "closed"
	if w := f.tick(); w != nil || pc.Status != "sent" {
		t.Fatalf("not sent when a place opened: %+v, %s", w, pc.Status)
	}
}

func TestOnePullRequestPerUserAndOrderIsKept(t *testing.T) {
	f := setupHandIn(t)
	first := f.verified("fn_1", "src/a.c", "one\n")
	second := f.verified("fn_2", "src/a.c", "one\ntwo\n")
	f.verified("fn_3", "src/b.c", "three\n")
	if w := f.tick(); w != nil {
		t.Fatalf("%+v", w)
	}
	if first.Status != "sent" || second.Status != "ready" || f.blobs[first.Blob] != "one\n" {
		t.Fatalf("the batch must hold only the oldest piece as it was then: %s %s %q", first.Status, second.Status, f.blobs[first.Blob])
	}
	wantWait(t, f.tick(), "yours", "still being reviewed")
	if f.created() != 1 {
		t.Fatalf("%d pull requests", f.created())
	}
	// Decided: the rest is checked against the new code before it leaves.
	f.find(101).State, f.find(101).Merged = "closed", true
	wantWait(t, f.tick(), "recheck", "next shift")
	if first.Status != "accepted" || f.created() != 1 {
		t.Fatalf("first is %s, %d pull requests", first.Status, f.created())
	}
}

func TestCoveredFilesAreSkipped(t *testing.T) {
	f := setupHandIn(t)
	f.setRules(3, 5, "")
	f.open("human", "fix", "", "src/a.c", "configure.py")
	a := f.verified("fn_1", "src/a.c", "one\n")
	a2 := f.verified("fn_2", "src/a.c", "one\ntwo\n")
	b := f.verified("fn_3", "src/b.c", "three\n")
	b.Updated = time.Now().Add(-13 * time.Hour)
	if w := f.tick(); w != nil {
		t.Fatalf("%+v", w)
	}
	if a.Status != "ready" || a2.Status != "ready" || b.Status != "sent" {
		t.Fatalf("%s %s %s", a.Status, a2.Status, b.Status)
	}
	if len(f.tree) != 1 || f.tree["src/b.c"] == nil {
		t.Fatalf("sent files: %v", f.tree)
	}
	if got := claimedSources(f.p); !got["src/a.c"] || got["src/b.c"] || got["configure.py"] {
		t.Fatalf("claims before starting a piece: %v", got)
	}
}

func TestBatchGathers(t *testing.T) {
	f := setupHandIn(t)
	f.setRules(3, 2, "")
	one := f.verified("fn_1", "src/a.c", "one\n")
	wantWait(t, f.tick(), "gather", "2 pieces are ready")
	f.verified("fn_2", "src/b.c", "two\n")
	three := f.verified("fn_3", "src/c.c", "three\n")
	if w := f.tick(); w != nil {
		t.Fatalf("%+v", w)
	}
	if one.Status != "sent" || three.Status != "ready" || len(f.tree) != 2 {
		t.Fatalf("%s %s %v", one.Status, three.Status, f.tree)
	}
}

func TestChangedUpstreamIsCheckedAgainFirst(t *testing.T) {
	f := setupHandIn(t)
	f.compare = []string{"configure.py", "src/a.c"}
	f.verified("fn_1", "src/a.c", "one\n")
	wantWait(t, f.tick(), "recheck", "code moved on")
	if len(f.writes) != 0 || !loadLedger("game").Recheck {
		t.Fatal("must be checked again before sending")
	}
}

// Another computer sends between our last look and our pull request. GitHub numbers theirs first.
func TestSecondOfTwoSimultaneousSendersStepsBack(t *testing.T) {
	cases := map[string]func(f *fakeGitHub){
		"no place left": func(f *fakeGitHub) { f.open("ann", "decompquest/ann-1", "", "src/x.c") },
		"same file":     func(f *fakeGitHub) { f.open("human", "fix", "", "src/a.c") },
	}
	for name, before := range cases {
		t.Run(name, func(t *testing.T) {
			f := setupHandIn(t)
			f.setRules(1, 1, "")
			f.before = before
			f.hide = 2 // GitHub's list needs a moment
			pc := f.verified("fn_1", "src/a.c", "one\n")
			f.tick()
			if pc.Status != "ready" || pc.PRURL != "" || f.find(102).State != "closed" || f.find(101).State != "open" {
				t.Fatalf("piece %s, ours %s, theirs %s", pc.Status, f.find(102).State, f.find(101).State)
			}
			if w := f.tick(); w == nil || (w.Code != "full" && w.Code != "claimed") {
				t.Fatalf("after stepping back: %+v", w)
			}
			if f.created() != 1 {
				t.Fatalf("%d pull requests", f.created())
			}
		})
	}
}

// The place is taken, or the user changes their mind, while the branch is being prepared.
func TestLastLookBeforeOpening(t *testing.T) {
	cases := map[string]struct {
		change func(f *fakeGitHub)
		code   string
	}{
		"full":       {func(f *fakeGitHub) { f.open("ann", "decompquest/ann-1", "", "src/x.c") }, "full"},
		"same file":  {func(f *fakeGitHub) { f.open("human", "fix", "", "src/a.c") }, "claimed"},
		"user stops": {func(f *fakeGitHub) { _ = keepHandInHere("game") }, "kept"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := setupHandIn(t)
			f.setRules(1, 1, "")
			f.atRef = c.change
			pc := f.verified("fn_1", "src/a.c", "one\n")
			wantWait(t, f.tick(), c.code, "")
			if f.created() != 0 || pc.Status != "ready" {
				t.Fatalf("%d pull requests, piece %s", f.created(), pc.Status)
			}
			if last := f.writes[len(f.writes)-1]; !strings.HasPrefix(last, "DELETE /repos/me/game/git/refs/heads/decompquest/") {
				t.Fatalf("the unused branch was left behind: %s", last)
			}
		})
	}
}

func TestFirstOfTwoSimultaneousSendersStays(t *testing.T) {
	f := setupHandIn(t)
	f.setRules(1, 1, "")
	pc := f.verified("fn_1", "src/a.c", "one\n")
	f.tick()
	pc.Settled = false
	f.open("ann", "decompquest/ann-1", "", "src/a.c") // arrived second
	f.tick()
	if pc.Status != "sent" || !pc.Settled || f.find(101).State != "open" {
		t.Fatalf("the first sender must stay: %+v", pc)
	}
}

func TestRuleGivesBothSidesTheSameAnswer(t *testing.T) {
	pull := func(n int, user string, files ...string) openPull {
		p := openPull{Files: files}
		p.Number, p.User.Login, p.Head.Ref = n, user, "decompquest/"+user
		return p
	}
	w := openWork{Pulls: []openPull{pull(9, "c", "src/c.c"), pull(7, "a", "src/a.c"), pull(8, "b", "src/b.c")}}
	for n, want := range map[int]bool{7: false, 8: false, 9: true, 10: false} {
		if _, back := w.mustStepBack(n, 2); back != want {
			t.Errorf("pull request %d steps back = %v, want %v", n, back, want)
		}
	}
	w.Pulls = append(w.Pulls, pull(11, "a", "src/q.c"))
	if _, back := w.mustStepBack(11, 10); !back {
		t.Error("a second pull request by the same user must step back")
	}
}

func TestLostConnectionDoesNotSendTwice(t *testing.T) {
	f := setupHandIn(t)
	pc := f.verified("fn_1", "src/a.c", "one\n")
	f.tick()
	pc.Status, pc.PRURL = "ready", "" // the app stopped before it could note the pull request
	f.tick()
	if pc.Status != "sent" || f.created() != 1 {
		t.Fatalf("%s after %d pull requests", pc.Status, f.created())
	}
}

func TestOutcomes(t *testing.T) {
	send := func(t *testing.T) (*handInFixture, *Piece, *fakePull) {
		f := setupHandIn(t)
		pc := f.verified("fn_1", "src/a.c", "one\n")
		f.tick()
		if pc.Status != "sent" {
			t.Fatal("not sent")
		}
		return f, pc, f.find(101)
	}
	commit := func(sha, message string) map[string]any {
		return map[string]any{"sha": sha, "commit": map[string]any{"message": message}}
	}
	t.Run("changes requested", func(t *testing.T) {
		_, pc, pull := send(t)
		pull.Reviews = []string{"COMMENTED", "CHANGES_REQUESTED"}
		refreshPRs()
		if v := handInView(true)["pieces"].(map[string]handInPiece)[pc.ID]; pc.Status != "sent" || v.State != "changes" {
			t.Fatalf("%s %+v", pc.Status, v)
		}
		pull.Reviews = append(pull.Reviews, "APPROVED")
		refreshPRs()
		if pc.Review != "" {
			t.Fatal("approved after changes must be plain sent again")
		}
	})
	t.Run("merged", func(t *testing.T) {
		_, pc, pull := send(t)
		pull.State, pull.Merged = "closed", true
		refreshPRs()
		if pc.Status != "accepted" {
			t.Fatal(pc.Status)
		}
	})
	t.Run("closed, squashed by hand with the number", func(t *testing.T) {
		f, pc, pull := send(t)
		pull.State, f.commits = "closed", []map[string]any{commit("c1", "Match fn_1 (#101)")}
		refreshPRs()
		if pc.Status != "accepted" {
			t.Fatal(pc.Status)
		}
	})
	t.Run("closed, same content committed", func(t *testing.T) {
		f, pc, pull := send(t)
		pull.State, f.commits, f.content["src/a.c@c1"] = "closed", []map[string]any{commit("c1", "tidy")}, pc.Blob
		refreshPRs()
		if pc.Status != "accepted" {
			t.Fatal(pc.Status)
		}
	})
	t.Run("closed, unrelated and reverted commits", func(t *testing.T) {
		f, pc, pull := send(t)
		pull.State = "closed"
		f.commits = []map[string]any{commit("c1", "other work (#1011)"), commit("c2", "Revert \"Match fn_1 (#101)\"")}
		f.content["src/a.c@c1"] = "different"
		refreshPRs()
		if pc.Status != "declined" || !retryCoolingDown(pc, time.Now()) {
			t.Fatalf("%s: a closed piece must not be done again", pc.Status)
		}
		// Added by the team a day later.
		f.commits = []map[string]any{commit("c3", "Match fn_1, from #101")}
		landedAt = map[string]time.Time{}
		refreshPRs()
		if pc.Status != "accepted" {
			t.Fatalf("landed later: %s", pc.Status)
		}
	})
}

func TestChecksArePoliteToGitHub(t *testing.T) {
	f := setupHandIn(t)
	for i := 0; i < 5; i++ {
		f.open("human", fmt.Sprint("fix", i), "", fmt.Sprintf("src/%d.c", i))
	}
	workToAvoid(f.p)
	if f.calls != 7 {
		t.Fatalf("%d requests for two lists and five pull requests", f.calls)
	}
	workToAvoid(f.p)
	if f.calls != 7 {
		t.Fatal("asked again within ten minutes")
	}
	if _, err := readOpenWork(f.p, 0); err != nil || f.calls != 9 || f.saved != 2 {
		t.Fatalf("a fresh look must cost two unchanged lists: calls %d, unchanged %d, %v", f.calls, f.saved, err)
	}
	f.limit = true
	_, _ = readOpenWork(f.p, 0)
	n := f.calls
	if w, err := readOpenWork(f.p, 0); err == nil || f.calls != n || len(w.Pulls) != 5 {
		t.Fatalf("must rest until GitHub's time and keep the last list: calls %d->%d, %v", n, f.calls, err)
	}
	if len(workToAvoid(f.p).claims(nil)) != 5 {
		t.Fatal("choosing a piece must still use the last list")
	}
}

func TestQueueSurvivesNewerProjectCode(t *testing.T) {
	f := setupHandIn(t)
	a, b, c := f.verified("fn_1", "src/a.c", "one\n"), f.verified("fn_2", "src/a.c", "one\ntwo\n"), f.verified("fn_3", "src/c.c", "three\n")
	sum := func(s string) string {
		path := filepath.Join(t.TempDir(), "x")
		_ = os.WriteFile(path, []byte(s), 0o644)
		return fileSHA1(path)
	}
	manifest := func(m map[string]string) {
		by, _ := json.Marshal(m)
		_ = os.WriteFile(manifestPath("game"), by, 0o644)
	}
	ready := map[string]*Piece{b.ID: b, c.ID: c} // the first one was accepted
	manifest(map[string]string{"__commit": "new", "src/a.c": sum("one\n")})
	keep, lost := replay(f.p, loadLedger("game"), ready)
	if len(keep) != 2 || len(lost) != 0 || keep[0].After["src/a.c"] != sum("one\ntwo\n") {
		t.Fatalf("keep %+v lost %v", keep, lost)
	}
	manifest(map[string]string{"__commit": "new", "src/a.c": sum("rewritten\n")})
	keep, lost = replay(f.p, loadLedger("game"), ready)
	if len(keep) != 1 || keep[0].Pieces[0] != c.ID || len(lost) != 1 || lost[0] != b.ID {
		t.Fatalf("work on a file the team rewrote must not overwrite it: keep %+v lost %v", keep, lost)
	}
	if err := setOverlay("game", keep); err != nil {
		t.Fatal(err)
	}
	if got, _ := overlayNow("game"); len(got) != 1 || got["src/c.c"] != sum("three\n") {
		t.Fatalf("accepted folder: %v", got)
	}
	_ = a
}

// After a decision the waiting pieces are rebuilt on the newest code, and only what still fits is sent.
func TestWaitingPiecesAreRebuiltOnNewestCode(t *testing.T) {
	oldCode, oldBuild := newestCode, buildReport
	t.Cleanup(func() { newestCode, buildReport = oldCode, oldBuild })
	upstream := map[string]string{"src/a.c": "a0\n", "src/b.c": "b0\n", "configure.py": "Object(NonMatching, \"b.c\"),\n"}
	linkFails, spoil := false, false
	newestCode = func(_ context.Context, p Project) error {
		_ = os.RemoveAll(baseDir(p.ID))
		m := map[string]string{"__commit": "fedcba9876543210fedcba9876543210fedcba98"}
		for rel, text := range upstream {
			path := filepath.Join(baseDir(p.ID), filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			_ = os.WriteFile(path, []byte(text), 0o644)
			m[rel] = fileSHA1(path)
		}
		b, _ := json.Marshal(m)
		return os.WriteFile(manifestPath(p.ID), b, 0o644)
	}
	// A pretend compiler: a function matches when its name is in one of the source files.
	buildReport = func(_ context.Context, p Project, full bool) (*Report, error) {
		if full && linkFails {
			return nil, fmt.Errorf("wrong checksum")
		}
		r := &Report{TotalCode: 100, Fns: map[string]FnInfo{}}
		all, changed := "", false
		for rel, from := range desired(p.ID) {
			b, _ := os.ReadFile(from)
			if rel != "configure.py" {
				all += string(b)
				changed = changed || string(b) != upstream[rel]
			}
		}
		for _, fn := range []string{"fn_1", "fn_2", "fn_3", "other"} {
			f := FnInfo{Unit: "u", Name: fn}
			if strings.Contains(all, fn) || (fn == "other" && !(spoil && changed)) {
				f.Match = 100
			}
			r.Fns["u|"+fn] = f
		}
		return r, nil
	}
	start := func(t *testing.T) (*handInFixture, *Piece, *Piece) {
		f := setupHandIn(t)
		upstream["src/a.c"], upstream["src/b.c"], linkFails, spoil = "a0\n", "b0\n", false, false
		if err := newestCode(context.Background(), f.p); err != nil {
			t.Fatal(err)
		}
		f.p.DolPath = "main.dol"
		projects[0] = f.p
		_ = os.MkdirAll(gameDir("game"), 0o755)
		_ = os.WriteFile(filepath.Join(gameDir("game"), "main.dol"), nil, 0o644)
		one := f.verified("fn_1", "src/a.c", "a0\nfn_1\n")
		two := f.verified("fn_2", "src/a.c", "a0\nfn_1\nfn_2\n")
		if f.tick(); one.Status != "sent" {
			t.Fatal("first batch not sent")
		}
		return f, one, two
	}
	settleIt := func(t *testing.T, f *handInFixture, merged bool) {
		f.find(101).State, f.find(101).Merged = "closed", merged
		wantWait(t, f.tick(), "recheck", "")
		delete(recheckAt, "game")
		if err := checkWaitingWork(context.Background(), f.p); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("merged", func(t *testing.T) {
		f, _, two := start(t)
		three := f.verified("fn_3", "src/b.c", "b0\nfn_3\n")
		upstream["src/a.c"] = "a0\nfn_1\n"
		settleIt(t, f, true)
		if w := f.tick(); w != nil || two.Status != "sent" || three.Status != "ready" {
			t.Fatalf("%+v %s %s", w, two.Status, three.Status)
		}
		if len(f.tree) != 1 || f.blobs[two.Blob] != "a0\nfn_1\nfn_2\n" || !strings.Contains(f.find(102).Body, "fedcba9876") {
			t.Fatalf("second pull request must hold only the second piece on the new code: %v", f.tree)
		}
	})
	t.Run("closed", func(t *testing.T) {
		f, one, two := start(t)
		settleIt(t, f, false)
		if one.Status != "declined" || two.Status != "tricky" || fileExists(filepath.Join(acceptedDir("game"), "src/a.c")) {
			t.Fatalf("a piece built on refused work must not carry it along: %s %s", one.Status, two.Status)
		}
	})
	t.Run("somebody else did it", func(t *testing.T) {
		f, _, two := start(t)
		upstream["src/a.c"] = "a0\nfn_1\ntheir fn_2\n"
		settleIt(t, f, true)
		if two.Status != "declined" || f.created() != 1 {
			t.Fatal(two.Status, f.created())
		}
	})
	t.Run("makes something else worse now", func(t *testing.T) {
		f, _, two := start(t)
		upstream["src/a.c"], spoil = "a0\nfn_1\n", true
		settleIt(t, f, true)
		if two.Status != "tricky" || f.created() != 1 {
			t.Fatal(two.Status, f.created())
		}
	})
	t.Run("matching flag no longer links", func(t *testing.T) {
		f, _, _ := start(t)
		three := &Piece{ID: "p3", Project: "game", Unit: "u", Function: "fn_3", Source: "src/b.c", Status: "working"}
		withState(func() { st.Pieces = append(st.Pieces, three) })
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "b"), []byte("b0\nfn_3\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "c"), []byte("Object(Matching, \"b.c\"),\n"), 0o644)
		saveAccepted("game", map[string]string{"src/b.c": filepath.Join(dir, "b"), "configure.py": filepath.Join(dir, "c")}, nil)
		finishPiece(three, "ready", 100, "")
		upstream["src/a.c"], linkFails = "a0\nfn_1\n", true
		upstream["configure.py"] = "# new line\n" + upstream["configure.py"]
		settleIt(t, f, true)
		if three.Status != "ready" || fileExists(filepath.Join(acceptedDir("game"), "configure.py")) {
			t.Fatalf("the piece is fine without the flag: %s", three.Status)
		}
		linkFails = false
	})
}

func TestShippedRules(t *testing.T) {
	rules, err := parseLaunchPolicy(registry.Launch)
	if err != nil {
		t.Fatal(err)
	}
	var list []Project
	if err := json.Unmarshal(embeddedProjects, &list); err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if e, ok := rules[p.ID]; !ok || !strings.EqualFold(e.Repo, p.Repo) {
			t.Errorf("%s has no hand-in rules for %s; add it to registry/launch.json with consent \"none\"", p.ID, p.Repo)
		}
	}
}

func TestRulesAreReadStrictly(t *testing.T) {
	good := fmt.Sprintf(testRules, 3, 3, `,"rules":["One file per pull request"]`)
	if _, err := parseLaunchPolicy([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string][2]string{
		"unknown setting":        {`"maxOpen":3`, `"maxOpen":3,"handIn":"github"`},
		"command":                {`"maxOpen":3`, `"maxOpen":3,"gate":"sh x"`},
		"agreed without link":    {`"consentUrl":"https://github.com/them/game/issues/1",`, ``},
		"link to another place":  {`them/game/issues/1`, `me/notes/issues/1`},
		"link with another host": {`https://github.com/them`, `https://github.com.evil.example/them`},
		"too many":               {`"maxOpen":3`, `"maxOpen":500`},
		"no batch":               {`"batch":3`, `"batch":0`},
		"odd consent":            {`"agreed"`, `"yes"`},
		"path in repository":     {`"repo":"them/game"`, `"repo":"them/../game"`},
		"branch elsewhere":       {`"maxOpen":3`, `"maxOpen":3,"branchPrefix":"../x/"`},
		"newer version":          {`"schema":1`, `"schema":2`},
		"hidden text":            {`One file`, `One\u202efile`},
	} {
		bad := strings.Replace(good, change[0], change[1], 1)
		if bad == good {
			t.Fatalf("%s: nothing changed", name)
		}
		// One bad line must stop its own project and no other.
		bad = strings.Replace(bad, `]}]}`, `]},{"id":"other","repo":"some/other","consent":"none"}]}`, 1)
		rules, err := parseLaunchPolicy([]byte(bad))
		if name == "newer version" {
			if err == nil {
				t.Error("a newer file version was accepted")
			}
			continue
		}
		if err != nil || rules["game"].agreed() || !rules["game"].unreadable || rules["other"].unreadable || rules["other"].Repo != "some/other" {
			t.Errorf("%s: %+v %v", name, rules, err)
		}
	}
	if _, err := parseLaunchPolicy([]byte(good + good)); err == nil {
		t.Error("two documents were accepted")
	}
}

func TestBadRulesKeepTheLastGoodCopy(t *testing.T) {
	f := setupHandIn(t)
	f.setRules(2, 1, `,"paused":true`)
	f.rules = `{"schema":1,"projects":[]}`
	polSeen, polTried = time.Time{}, time.Time{}
	if refreshPolicy() == nil {
		t.Fatal("broken rules accepted")
	}
	pol = nil // restart
	if e := policyFor(f.p); !e.Paused || e.MaxOpen != 2 {
		t.Fatalf("last good rules lost: %+v", e)
	}
}

func TestSendingNeedsTheReleaseSwitch(t *testing.T) {
	if handInBuild != "false" {
		t.Fatal("a plain build must keep work local; only the release build turns sending on")
	}
	if defaultConfig().HandIn != "" {
		t.Fatal("a fresh install must not have chosen a way to send work")
	}
}

func TestViewersDoNotSeeTheAccount(t *testing.T) {
	setupHandIn(t)
	if v := handInView(false); v["user"] != "" || v["signedIn"] != false || v["flow"] != nil {
		t.Fatalf("%v", v)
	}
	// The same through the address: a watch-only visitor, or a page that points its own name at this computer.
	devMu.Lock()
	old := dev
	dev = DeviceFlow{UserCode: "WDJB-MJHT", Status: "waiting"}
	devMu.Unlock()
	t.Cleanup(func() { devMu.Lock(); dev = old; devMu.Unlock() })
	cfg.LinkSecret = "fixture-control-key"
	ask := func(host, key string) string {
		r := httptest.NewRequest("GET", "http://"+host+"/api/github", nil)
		r.RemoteAddr = "127.0.0.1:1"
		if key != "" {
			r.Header.Set("X-SC-Key", key)
		}
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		return w.Body.String()
	}
	if got := ask("evil.example", ""); strings.Contains(got, "WDJB") || strings.Contains(got, `"me"`) {
		t.Fatalf("shown to a visitor: %s", got)
	}
	for _, got := range []string{ask("127.0.0.1", ""), ask("home.example", cfg.LinkSecret)} {
		if !strings.Contains(got, "WDJB") || !strings.Contains(got, `"me"`) {
			t.Fatalf("hidden from the owner: %s", got)
		}
	}
}

func TestViewersDoNotSeeTheAISignIn(t *testing.T) {
	setupHandIn(t)
	r := httptest.NewRequest("GET", "http://evil.example/api/provider", nil)
	r.RemoteAddr = "127.0.0.1:1"
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	if w.Code != 403 || strings.Contains(w.Body.String(), "loggedIn") {
		t.Fatalf("a visitor got %d %s", w.Code, w.Body.String())
	}
}
