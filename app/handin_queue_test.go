package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// standIn replaces the download and the compiler: a function matches when its name is in a source file.
type standIn struct {
	upstream map[string]string
	bad      func(text map[string]string) string                  // this function does not match
	fail     func(n int, text map[string]string, full bool) error // the n-th build stops
	builds   int
	commit   string // testPin when empty
}

func (c *standIn) write(id string) {
	_ = os.RemoveAll(baseDir(id))
	commit := c.commit
	if commit == "" {
		commit = testPin
	}
	m := map[string]string{"__commit": commit}
	for rel, text := range c.upstream {
		path := filepath.Join(baseDir(id), filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, []byte(text), 0o644)
		m[rel] = fileSHA1(path)
	}
	b, _ := json.Marshal(m)
	_ = os.WriteFile(manifestPath(id), b, 0o644)
}

func useStandIn(t *testing.T, upstream map[string]string) (*handInFixture, *standIn) {
	f := setupHandIn(t)
	c := &standIn{upstream: upstream}
	oldCode, oldBuild := newestCode, buildReport
	t.Cleanup(func() { newestCode, buildReport = oldCode, oldBuild; delete(recheckAt, "game") })
	newestCode = func(_ context.Context, p Project) error { c.write(p.ID); return nil }
	buildReport = func(_ context.Context, p Project, full bool) (*Report, error) {
		c.builds++
		text := map[string]string{}
		for rel, from := range desired(p.ID) {
			b, _ := os.ReadFile(from)
			text[rel] = string(b)
		}
		if c.fail != nil {
			if err := c.fail(c.builds, text, full); err != nil {
				return nil, err
			}
		}
		r, all, bad := &Report{TotalCode: 100, Fns: map[string]FnInfo{}}, "", ""
		if c.bad != nil {
			bad = c.bad(text)
		}
		for rel, s := range text {
			if rel != "configure.py" {
				all += s
			}
		}
		for i := 1; i <= 9; i++ {
			fn := fmt.Sprint("fn_", i)
			x := FnInfo{Unit: "u", Name: fn}
			if strings.Contains(all, fn) && fn != bad {
				x.Match = 100
			}
			r.Fns["u|"+fn] = x
		}
		return r, nil
	}
	c.write("game")
	f.p.DolPath = "main.dol"
	projects[0] = f.p
	_ = os.MkdirAll(gameDir("game"), 0o755)
	_ = os.WriteFile(filepath.Join(gameDir("game"), "main.dol"), nil, 0o644)
	return f, c
}

func wantStatus(t *testing.T, want map[*Piece]string) {
	t.Helper()
	for pc, s := range want {
		if pc.Status != s {
			t.Errorf("%s is %s (%s), want %s", pc.ID, pc.Status, pc.Note, s)
		}
	}
}

func accepted(rel string) bool { return fileExists(filepath.Join(acceptedDir("game"), rel)) }

func waitingFour(t *testing.T) (*handInFixture, *standIn, [4]*Piece) {
	f, c := useStandIn(t, map[string]string{"src/a.c": "a\n", "src/b.c": "b\n", "src/c.c": "c\n", "src/z.c": "z\n"})
	p := [4]*Piece{f.verified("fn_1", "src/a.c", "a\nfn_1\n"), f.verified("fn_2", "src/b.c", "b\nfn_2\n"),
		f.verified("fn_3", "src/b.c", "b\nfn_2\nfn_3\n"), f.verified("fn_4", "src/c.c", "c\nfn_4\n")}
	c.upstream["src/z.c"] = "newer\n"
	markRecheck("game")
	return f, c, p
}

func TestOneMisfitDoesNotTakeTheOthersAlong(t *testing.T) {
	for name, spoil := range map[string]func(c *standIn){
		"no longer matches": func(c *standIn) {
			c.bad = func(text map[string]string) string {
				if strings.Contains(text["src/b.c"], "fn_2") {
					return "fn_2"
				}
				return ""
			}
		},
		"no longer builds": func(c *standIn) {
			c.fail = func(_ int, text map[string]string, _ bool) error {
				if strings.Contains(text["src/b.c"], "fn_2") {
					return errors.New("ninja failed: exit status 1")
				}
				return nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, c, p := waitingFour(t)
			spoil(c)
			if err := checkWaitingWork(context.Background(), f.p); err != nil {
				t.Fatal(err)
			}
			wantStatus(t, map[*Piece]string{p[0]: "ready", p[1]: "tricky", p[2]: "tricky", p[3]: "ready"})
			if !accepted("src/a.c") || accepted("src/b.c") || !accepted("src/c.c") {
				t.Error("the accepted folder must hold exactly the pieces that fit")
			}
			if l := loadLedger("game"); l.Recheck || len(l.Steps) != 2 || len(l.Overlay) != 2 {
				t.Errorf("queue %+v", l)
			}
		})
	}
}

func TestPassingBuildProblemsKeepEverything(t *testing.T) {
	all := func(p [4]*Piece) map[*Piece]string {
		return map[*Piece]string{p[0]: "ready", p[1]: "ready", p[2]: "ready", p[3]: "ready"}
	}
	t.Run("disk full for a while", func(t *testing.T) {
		f, c, p := waitingFour(t)
		c.fail = func(_ int, text map[string]string, _ bool) error {
			if strings.Contains(text["src/a.c"], "fn_1") {
				return errors.New("ninja failed: exit status 1\nwrite build/a.o: no space left on device")
			}
			return nil
		}
		if checkWaitingWork(context.Background(), f.p) == nil {
			t.Error("must say that it could not finish")
		}
		wantStatus(t, all(p))
		if !accepted("src/a.c") || !accepted("src/b.c") || !loadLedger("game").Recheck {
			t.Error("the finished files must stay in place and be checked again")
		}
		c.fail = nil
		if err := checkWaitingWork(context.Background(), f.p); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, all(p))
		if l := loadLedger("game"); l.Recheck || len(l.Steps) != 4 {
			t.Errorf("queue %+v", l)
		}
	})
	t.Run("nothing builds any more", func(t *testing.T) {
		f, c, p := waitingFour(t)
		c.fail = func(n int, _ map[string]string, _ bool) error {
			if n > 1 {
				return errors.New("compiler could not start")
			}
			return nil
		}
		if checkWaitingWork(context.Background(), f.p) == nil {
			t.Error("must say that it could not finish")
		}
		wantStatus(t, all(p))
	})
	t.Run("one stumble", func(t *testing.T) {
		f, c, p := waitingFour(t)
		c.fail = func(n int, _ map[string]string, _ bool) error {
			if n == 2 {
				return errors.New("killed")
			}
			return nil
		}
		if err := checkWaitingWork(context.Background(), f.p); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, all(p))
	})
}

// Work saved by the present release has no queue. It must leave in small batches all the same.
func TestOldWorkIsSplitByFile(t *testing.T) {
	forget := func() { _ = os.RemoveAll(ledgerDir("game")) }
	files := func(n int) map[string]string {
		up := map[string]string{}
		for i := 1; i <= n; i++ {
			up[fmt.Sprintf("src/%d.c", i)] = fmt.Sprintln(i)
		}
		return up
	}
	add := func(f *handInFixture, i int) *Piece {
		return f.verified(fmt.Sprint("fn_", i), fmt.Sprintf("src/%d.c", i), fmt.Sprintf("%d\nfn_%d\n", i, i))
	}
	t.Run("limit and strangers", func(t *testing.T) {
		f, _ := useStandIn(t, files(6))
		f.setRules(3, 2, "")
		var p []*Piece
		for i := 1; i <= 6; i++ {
			p = append(p, add(f, i))
		}
		forget()
		f.open("human", "fix", "", "src/1.c")
		if w := f.tick(); w != nil {
			t.Fatalf("%+v", w)
		}
		wantStatus(t, map[*Piece]string{p[0]: "ready", p[1]: "sent", p[2]: "sent", p[3]: "ready", p[5]: "ready"})
		if len(f.tree) != 2 {
			t.Errorf("sent %v", f.tree)
		}
	})
	t.Run("one upstream change", func(t *testing.T) {
		f, c := useStandIn(t, files(3))
		p := []*Piece{add(f, 1), add(f, 2), add(f, 3)}
		forget()
		if err := checkWaitingWork(context.Background(), f.p); err != nil { // before the next piece starts
			t.Fatal(err)
		}
		c.upstream["src/2.c"] = "rewritten\n"
		markRecheck("game")
		if err := checkWaitingWork(context.Background(), f.p); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, map[*Piece]string{p[0]: "ready", p[1]: "tricky", p[2]: "ready"})
	})
	t.Run("a new piece on top", func(t *testing.T) {
		f, _ := useStandIn(t, files(3))
		add(f, 1)
		add(f, 2)
		forget()
		add(f, 3)
		if l := loadLedger("game"); len(l.Steps) != 3 {
			t.Errorf("%d steps: %+v", len(l.Steps), l.Steps)
		}
	})
	t.Run("shared header stays together and waits", func(t *testing.T) {
		f, _ := useStandIn(t, map[string]string{"src/1.c": "#include \"mid.h\"\n", "src/2.c": "#include \"game/shared.h\"\n", "src/3.c": "3\n",
			"include/mid.h": "#include \"game/shared.h\"\n", "include/game/shared.h": "old\n"})
		one := f.verified("fn_1", "src/1.c", "#include \"mid.h\"\nfn_1\n")
		two := f.verified("fn_2", "src/2.c", "#include \"game/shared.h\"\nfn_2\n")
		from := filepath.Join(t.TempDir(), "h")
		_ = os.WriteFile(from, []byte("new\n"), 0o644)
		saveAccepted("game", map[string]string{"include/game/shared.h": from}, nil)
		three := add(f, 3)
		forget()
		if w := f.tick(); w != nil {
			t.Fatalf("%+v", w)
		}
		wantStatus(t, map[*Piece]string{one: "ready", two: "ready", three: "sent"})
		if len(f.tree) != 1 {
			t.Errorf("sent %v", f.tree)
		}
		f.find(101).State, f.find(101).Merged = "closed", true
		refreshPRs()
		if err := startAgain(f); err != nil {
			t.Fatal(err)
		}
		wantWait(t, f.tick(), "held", "2 pieces belong together")
	})
	t.Run("matching flags", func(t *testing.T) {
		up := files(2)
		up["configure.py"] = "Object(NonMatching, \"1.c\"),\nObject(NonMatching, \"2.c\"),\n"
		f, _ := useStandIn(t, up)
		add(f, 1)
		two := add(f, 2)
		from := filepath.Join(t.TempDir(), "c")
		_ = os.WriteFile(from, []byte("Object(Matching, \"1.c\"),\nObject(Matching, \"2.c\"),\n"), 0o644)
		saveAccepted("game", map[string]string{"configure.py": from}, nil)
		forget()
		f.open("human", "fix", "", "src/1.c")
		if w := f.tick(); w != nil {
			t.Fatalf("%+v", w)
		}
		wantStatus(t, map[*Piece]string{two: "sent"})
		sha, _ := f.tree["configure.py"].(string)
		if f.blobs[sha] != "Object(NonMatching, \"1.c\"),\nObject(Matching, \"2.c\"),\n" {
			t.Errorf("configure.py sent as %q", f.blobs[sha])
		}
	})
}

func startAgain(f *handInFixture) error {
	delete(recheckAt, "game")
	return checkWaitingWork(context.Background(), f.p)
}

// The user moved on to another game, or this one is finished: its waiting pieces are still checked.
func TestWaitingWorkIsCheckedWithoutTheGameBeingOn(t *testing.T) {
	_, _, p := waitingFour(t)
	disableHandIn = true // only the check matters here
	cfg.ShiftActive, cfg.Projects = true, []ProjectChoice{{ID: "game", Enabled: false, GameOK: true}}
	tickAndWait(t)
	if loadLedger("game").Recheck {
		t.Error("still waiting for a check")
	}
	wantStatus(t, map[*Piece]string{p[0]: "ready", p[3]: "ready"})
	markRecheck("game")
	cfg.ShiftActive = false
	tickAndWait(t)
	if !loadLedger("game").Recheck {
		t.Error("nothing may be built outside a shift")
	}
}

func branches(f *handInFixture) (made, removed int) {
	for _, w := range f.writes {
		if w == "POST /repos/me/game/git/refs" {
			made++
		}
		if strings.HasPrefix(w, "DELETE /repos/me/game/git/refs/heads/") {
			removed++
		}
	}
	return made, removed
}

func TestRefusedPullRequestLeavesNoBranches(t *testing.T) {
	f := setupHandIn(t)
	pc := f.verified("fn_1", "src/a.c", "one\n")
	f.refuse = 422
	w := f.tick()
	if made, removed := branches(f); made != 1 || removed != 1 {
		t.Errorf("made %d, removed %d", made, removed)
	}
	if w == nil || w.Retry < 12*time.Hour || pc.Status != "ready" {
		t.Errorf("a refusal must wait much longer: %+v", w)
	}
	f = setupHandIn(t)
	f.verified("fn_1", "src/a.c", "one\n")
	f.refuse = 502 // no clear answer: the pull request may exist
	f.tick()
	if made, removed := branches(f); made != 1 || removed != 0 {
		t.Errorf("no clear answer: made %d, removed %d", made, removed)
	}
	for i := 0; i < 5; i++ {
		f.tick()
	}
	if made, removed := branches(f); made-removed != 1 {
		t.Errorf("after more tries: made %d, removed %d", made, removed)
	}
}

func TestClaimIssuesAreRespected(t *testing.T) {
	issue := func(n int, user, title string) map[string]any {
		return map[string]any{"number": n, "title": title, "user": map[string]any{"login": user}}
	}
	many := []map[string]any{}
	for i := 0; i < 130; i++ {
		many = append(many, issue(i, "ann", fmt.Sprintf("question %d", i)))
	}
	t.Run("on a later page", func(t *testing.T) {
		f := setupHandIn(t)
		f.issues = append(many, issue(200, "ann", "claim: game/a.cpp"), issue(201, "me", "claim: game/b.cpp"))
		if got := claimedSources(f.p); !got["a.cpp"] || got["b.cpp"] {
			t.Errorf("claims %v", got)
		}
		pc, own := f.verified("fn_1", "src/game/a.cpp", "one\n"), f.verified("fn_2", "src/game/b.cpp", "two\n")
		f.tick()
		wantStatus(t, map[*Piece]string{pc: "ready", own: "sent"})
	})
	t.Run("made at the last moment", func(t *testing.T) {
		f := setupHandIn(t)
		f.atRef = func(f *fakeGitHub) { f.issues = []map[string]any{issue(1, "ann", "claim: a")} }
		f.verified("fn_1", "src/game/a.cpp", "one\n")
		wantWait(t, f.tick(), "claimed", "")
		if f.created() != 0 {
			t.Error("sent over a claim")
		}
	})
	t.Run("list cannot be read", func(t *testing.T) {
		f := setupHandIn(t)
		f.noList = true
		f.verified("fn_1", "src/game/a.cpp", "one\n")
		wantWait(t, f.tick(), "check", "")
		if len(f.writes) != 0 {
			t.Errorf("writes %v", f.writes)
		}
	})
}

func TestTeamsOwnRules(t *testing.T) {
	t.Run("branch names", func(t *testing.T) {
		f := setupHandIn(t)
		f.setRules(3, 1, `,"branchPrefix":"unit/"`)
		pc := f.verified("fn_1", "src/JSystem/JAudio/JASHeapCtrl.cpp", "one\n")
		if w := f.tick(); w != nil {
			t.Fatalf("%+v", w)
		}
		pull := f.find(101)
		if !strings.HasPrefix(pull.Branch, "unit/JSystem__JAudio__JASHeapCtrl-") {
			t.Errorf("branch %s", pull.Branch)
		}
		var w openWork
		w.Pulls = []openPull{{}}
		w.Pulls[0].Body, w.Pulls[0].Head.Ref = pull.Body, pull.Branch
		if len(w.decompQuest()) != 1 || !pc.Settled {
			t.Error("must still be recognised, counted and checked for a second sender")
		}
	})
	t.Run("claims by issue", func(t *testing.T) {
		f := setupHandIn(t)
		f.setRules(3, 1, `,"claimIssue":true`)
		f.verified("fn_1", "src/a.cpp", "one\n")
		wantWait(t, f.tick(), "rules", "claimed on GitHub first")
		if len(f.writes) != 0 {
			t.Errorf("writes %v", f.writes)
		}
	})
}

// A held header stops only the pieces that use it.
func TestHeldHeaderStopsOnlyItsUsers(t *testing.T) {
	f, _ := useStandIn(t, map[string]string{"src/1.c": "#include \"h.h\"\n", "src/2.c": "#include \"h.h\"\n", "src/3.c": "3\n", "include/h.h": "old\n"})
	f.setRules(3, 5, "")
	f.open("human", "fix", "", "src/1.c")
	from := filepath.Join(t.TempDir(), "h")
	_ = os.WriteFile(from, []byte("new\n"), 0o644)
	saveAccepted("game", map[string]string{"include/h.h": from}, nil)
	one := f.verified("fn_1", "src/1.c", "#include \"h.h\"\nfn_1\n")
	two := f.verified("fn_2", "src/2.c", "#include \"h.h\"\nfn_2\n")
	three := f.verified("fn_3", "src/3.c", "3\nfn_3\n")
	three.Updated = time.Now().Add(-13 * time.Hour)
	f.tick()
	wantStatus(t, map[*Piece]string{one: "ready", two: "ready", three: "sent"})
}

// tickAndWait lets the work a tick starts in the background finish.
func tickAndWait(t *testing.T) {
	t.Helper()
	tick()
	for i := 0; anyRunning(); i++ {
		if i > 2000 {
			t.Fatal("the work did not end")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
