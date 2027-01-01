package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const teamText = `{"schema":1,"repo":"them/game","acceptsAI":true,"noGameFiles":true,"contact":"lead"`

// agreedByFile: the project's team agreed with a file in its repository. The answer can be changed with *file.
func agreedByFile(t *testing.T) (*handInFixture, *string, *int) {
	f := setupHandIn(t)
	file, asked := teamText+`}`, 0
	raw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path != "/them/game/main/decompquest.json" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		switch file {
		case "":
			http.NotFound(w, r)
		case "down":
			http.Error(w, "x", http.StatusBadGateway)
		default:
			_, _ = w.Write([]byte(file))
		}
	}))
	old := teamRawBase
	teamRawBase = raw.URL
	t.Cleanup(func() { raw.Close(); teamRawBase = old })
	f.setRules(5, 1, "")
	f.rules = strings.Replace(f.rules, "/issues/1", "/blob/main/decompquest.json", 1)
	polSeen, polTried = time.Time{}, time.Time{}
	if err := refreshPolicy(); err != nil {
		t.Fatal(err)
	}
	return f, &file, &asked
}

func TestTeamFileIsReadBeforeSending(t *testing.T) {
	for name, c := range map[string]struct{ file, code string }{
		"deleted":        {"", "consent"},
		"broken":         {`{"schema":1`, "consent"},
		"misspelled":     {teamText + `,"pausd":true}`, "consent"},
		"for another":    {strings.Replace(teamText, "them/game", "famous/game", 1) + `}`, "consent"},
		"no to AI":       {strings.Replace(teamText, `"acceptsAI":true`, `"acceptsAI":false`, 1) + `}`, "consent"},
		"paused":         {teamText + `,"paused":true}`, "paused"},
		"none for now":   {teamText + `,"maxOpen":0}`, "full"},
		"claims":         {teamText + `,"claim":"issue"}`, "rules"},
		"extra check":    {teamText + `,"extraCheck":"make check"}`, "rules"},
		"another branch": {teamText + `,"targetBranch":"dev"}`, "paused"},
		"unreachable":    {"down", "check"},
	} {
		t.Run(name, func(t *testing.T) {
			f, file, _ := agreedByFile(t)
			*file = c.file
			pc := f.verified("a", "src/a.c", "int a;\n")
			maybeHandIn(f.p)
			w := handWait["game"]
			if len(f.writes) != 0 || pc.Status != "ready" {
				t.Fatalf("sent: %q", f.writes)
			}
			if w == nil || c.code != "full" && w.Code != c.code {
				t.Fatalf("%+v, want %s", w, c.code)
			}
		})
	}
}

func TestTeamFileAllowsAndIsNotReadTooOften(t *testing.T) {
	f, file, asked := agreedByFile(t)
	*file = teamText + `,"maxOpen":2,"batch":1,"branchPrefix":"unit/","pullTitle":"Match {file} ({count})","doNotTouch":["src/sdk/"],"aiConditions":"Read our guide"}`
	pc := f.verified("a", "src/a.c", "int a;\n")
	maybeHandIn(f.p)
	if pc.Status != "sent" || !strings.HasPrefix(f.find(101).Branch, "unit/") || *asked != 1 {
		t.Fatalf("%+v, %d reads, wait %+v", pc, *asked, handWait["game"])
	}
	e := policyFor(f.p)
	if e.MaxOpen != 2 || e.Batch != 1 || e.asks()[0] != "Read our guide" || pullTitle(e, []*Piece{pc}, "x") != "Match src/a.c (1)" {
		t.Fatalf("%+v", e)
	}
	if !offLimits(f.p, "src/sdk/os.c") || offLimits(f.p, "src/a.c") || adapterSourceAllowed(f.p, "src/sdk/os.c") || !adapterSourceAllowed(f.p, "src/a.c") {
		t.Fatal("protected files are not protected")
	}
}

func TestHandInKeepsRegistryPauseInEitherRefreshOrder(t *testing.T) {
	for _, first := range []string{"registry", "team"} {
		t.Run(first+" first", func(t *testing.T) {
			f, _, asked := agreedByFile(t)
			pc := f.verified("a", "src/a.c", "int a;\n")
			if first == "team" {
				if err := refreshTeamFile(f.p); err != nil {
					t.Fatal(err)
				}
			}
			f.rules = strings.Replace(f.rules, `"batch":1`, `"batch":1,"paused":true,"pauseReason":"release"`, 1)
			polSeen, polTried = time.Time{}, time.Time{}
			wantWait(t, f.tick(), "paused", "release")
			if *asked != 1 || partnerURL(f.p) != "" || pc.Status != "ready" || len(f.writes) != 0 {
				t.Fatal("team file overrode the registry pause")
			}
		})
	}
}

func TestWatcherRechecksBlockedTeamBeforeHandIn(t *testing.T) {
	for name, body := range map[string]string{
		"paused":    teamText + `,"paused":true}`,
		"deleted":   "",
		"withdrawn": strings.Replace(teamText, `"acceptsAI":true`, `"acceptsAI":false`, 1) + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			f, file, asked := agreedByFile(t)
			link := partnerURL(f.p)
			*file = body
			pc := f.verified("a", "src/a.c", "int a;\n")
			if f.tick() == nil || partnerURL(f.p) != "" || len(f.writes) != 0 {
				t.Fatal("team's answer did not block hand-in")
			}
			refreshProjectStatus(time.Now())
			if *asked != 1 {
				t.Fatal("watcher reread a fresh answer")
			}
			last := teamSeen[link]
			last.at = time.Now().Add(-2 * policyEvery)
			teamSeen[link] = last
			*file = "down"
			refreshProjectStatus(time.Now())
			if partnerURL(f.p) != "" || f.tick() == nil || len(f.writes) != 0 {
				t.Fatal("failed check cleared the team's answer")
			}
			*file = teamText + `,"batch":1}`
			refreshProjectStatus(time.Now())
			if *asked != 3 || partnerURL(f.p) != link || f.tick() != nil || pc.Status != "sent" {
				t.Fatal("watcher did not restore promotion and hand-in after the team resumed")
			}
		})
	}
}

func TestAgreementElsewhereNeedsNoFile(t *testing.T) {
	f := setupHandIn(t)
	if err := refreshTeamFile(f.p); err != nil || !policyFor(f.p).agreed() {
		t.Fatal("an agreement in an issue must keep working")
	}
	for _, u := range []string{"https://github.com/them/game/blob/a/../b/decompquest.json", "https://github.com/evil/game/blob/main/decompquest.json",
		"https://github.com/them/game/blob/decompquest.json", "https://github.com/them/game/blob/main/x.json"} {
		if b := teamFileBranch(launchEntry{Repo: "them/game", ConsentURL: u}); b != "" {
			t.Errorf("%s: %q", u, b)
		}
	}
}

func TestPinnedProjectNeverBuildsTheBranch(t *testing.T) {
	isolateShift(t)
	var asked []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		http.NotFound(w, r)
	}))
	old := githubAPIBase
	githubAPIBase = api.URL
	t.Cleanup(func() { api.Close(); githubAPIBase = old })
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the download itself is not wanted here
	if _, err := fetchProject(ctx, Project{ID: "game", Repo: "them/game", Branch: "main", Pin: strings.Repeat("a", 40)}); err == nil {
		t.Fatal("downloaded with a cancelled request")
	}
	if len(asked) != 0 {
		t.Fatalf("looked up the branch: %q", asked)
	}
}

func TestSubmittedProjectBeingCheckedIsNotAvailable(t *testing.T) {
	p := Project{ID: "x", Repo: "a/b", Console: "GameCube", Template: "dtk", AIPolicy: "welcomes", Review: "Being checked. This project has build scripts of its own."}
	if projectAvailable(p) || laterReason(p) != "Being checked before anybody's computer runs them" {
		t.Fatal(laterReason(p))
	}
}

func TestOnlyATeamThatSaidYesIsStarred(t *testing.T) {
	f := setupHandIn(t)
	star := func() (bool, string) {
		for _, v := range buildState(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/state", nil))["projects"].([]ProjectView) {
			if v.ID == f.p.ID {
				return v.Partner, v.PartnerURL
			}
		}
		t.Fatal("project missing")
		return false, ""
	}
	if on, link := star(); !on || link != "https://github.com/them/game/issues/1" {
		t.Fatalf("agreed team: %v %q", on, link)
	}
	f.setRules(3, 3, `,"paused":true`)
	if on, link := star(); on || link != "" {
		t.Fatal("a paused team must not be promoted")
	}
	f.rules = `{"schema":1,"projects":[{"id":"game","repo":"them/game","consent":"none","maxOpen":3,"batch":3}]}`
	polMu.Lock()
	pol, polSeen, polTried = nil, time.Time{}, time.Time{}
	polMu.Unlock()
	_ = os.Remove(launchPolicyPath())
	_ = refreshPolicy()
	if on, _ := star(); on {
		t.Fatal("a team that never said yes is starred")
	}
}

func TestPartnerFollowsNewerRegistryAndTeamFile(t *testing.T) {
	isolateShift(t)
	oldPolicy, seen, tried := pol, polSeen, polTried
	oldTransport, oldTeams := http.DefaultTransport, teamSeen
	t.Cleanup(func() {
		pol, polSeen, polTried = oldPolicy, seen, tried
		http.DefaultTransport, teamSeen = oldTransport, oldTeams
	})
	p := Project{ID: "game", Repo: "them/game"}
	withProjects(t, p.ID)
	projects[0] = p
	const link = "https://github.com/them/game/blob/main/decompquest.json"
	teamSeen = map[string]teamAnswer{}
	byFile := strings.Replace(testRules, "/issues/1", "/blob/main/decompquest.json", 1)
	rules, file := fmt.Sprintf(byFile, 3, 1, ""), teamText+`,"doNotTouch":["src/sdk/"]}`
	http.DefaultTransport = toolDownloadTransport(func(r *http.Request) (*http.Response, error) {
		body := rules
		status := http.StatusOK
		switch r.URL.String() {
		case launchURL():
		case teamRawBase + "/them/game/main/decompquest.json":
			body = file
			if file == "" {
				status = http.StatusNotFound
			}
		default:
			t.Fatalf("unexpected request: %s", r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	check := func(want bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost/api/state", nil)
		v := buildState(req)["projects"].([]ProjectView)[0]
		if v.Partner != want || want && v.PartnerURL != link || !want && v.PartnerURL != "" {
			t.Fatalf("want partner=%v, got %v %q", want, v.Partner, v.PartnerURL)
		}
	}
	refresh := func() {
		polSeen, polTried = time.Time{}, time.Time{}
		refreshProjectStatus(time.Now())
	}
	expireTeam := func() {
		last := teamSeen[link]
		last.at = time.Now().Add(-2 * policyEvery)
		teamSeen[link] = last
	}
	refresh()
	check(true)
	if err := refreshTeamFile(p); err != nil {
		t.Fatal(err)
	}
	check(true)
	rules = fmt.Sprintf(byFile, 3, 1, `,"paused":true`)
	refresh()
	check(false)
	if !policyFor(p).Paused || !offLimits(p, "src/sdk/os.c") {
		t.Fatal("work must respect both the newer pause and the team's file restrictions")
	}
	expireTeam()
	refresh() // registry first, then the unchanged team file
	check(false)
	rules = fmt.Sprintf(byFile, 3, 1, "")
	refresh()
	check(true)
	readOriginal := func(body string) {
		t.Helper()
		file = body
		expireTeam()
		if err := refreshTeamFile(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, negative := range []string{teamText + `,"paused":true}`, "", strings.Replace(teamText, `"acceptsAI":true`, `"acceptsAI":false`, 1) + `}`} {
		readOriginal(negative)
		check(false)
		refresh() // the same registry copy is still online
		check(false)
		if e := policyFor(p); e.agreed() && !e.Paused {
			t.Fatal("registry download overrode the team's answer")
		}
		file = teamText + `}`
		expireTeam()
		refreshProjectStatus(time.Now())
		check(true)
	}
}

func TestPreviewWatcherRefreshesPartnersWithoutHandIn(t *testing.T) {
	isolateShift(t)
	oldTransport, oldOff := http.DefaultTransport, disableHandIn
	oldPolicy, seen, tried := pol, polSeen, polTried
	t.Cleanup(func() {
		http.DefaultTransport, disableHandIn = oldTransport, oldOff
		pol, polSeen, polTried = oldPolicy, seen, tried
	})
	disableHandIn = true
	var rules string
	http.DefaultTransport = toolDownloadTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != launchURL() {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(rules))}, nil
	})
	p := Project{ID: "game", Repo: "them/game"}
	withProjects(t, p.ID)
	projMu.Lock()
	projects[0] = p
	projMu.Unlock()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/state", nil)
	for _, paused := range []bool{false, true, false} {
		rules = fmt.Sprintf(testRules, 3, 1, fmt.Sprintf(`,"paused":%t`, paused))
		polSeen, polTried = time.Time{}, time.Time{}
		refreshProjectStatus(time.Now())
		v := buildState(req)["projects"].([]ProjectView)[0]
		if v.Partner == paused || (v.PartnerURL != "") == paused {
			t.Fatalf("paused=%v, partner=%v link=%q", paused, v.Partner, v.PartnerURL)
		}
		if e := policyFor(p); !e.agreed() || e.Paused != paused || handInGate(p).Code != "disabled" {
			t.Fatalf("paused=%v, got %+v", paused, e)
		}
	}
}
