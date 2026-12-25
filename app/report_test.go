package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sparecycles/sparecycles/internal/report"
)

type seenRequest struct{ method, path, body, headers string }

// fakeService records everything this app sends out.
func fakeService(t *testing.T, code int, answer string) func() []seenRequest {
	t.Helper()
	var mu sync.Mutex
	var seen []seenRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var h strings.Builder
		_ = r.Header.Write(&h)
		mu.Lock()
		seen = append(seen, seenRequest{r.Method, r.URL.RequestURI(), string(b), h.String()})
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = io.WriteString(w, answer)
	}))
	old := serviceURL
	serviceURL = srv.URL
	t.Cleanup(func() { srv.Close(); serviceURL = old; setCommunity(Community{}) })
	return func() []seenRequest { mu.Lock(); defer mu.Unlock(); return append([]seenRequest(nil), seen...) }
}

func withProjects(t *testing.T, ids ...string) {
	t.Helper()
	projMu.Lock()
	old := projects
	projects = nil
	for _, id := range ids {
		projects = append(projects, Project{ID: id})
	}
	projMu.Unlock()
	t.Cleanup(func() { projMu.Lock(); projects = old; projMu.Unlock() })
}

func postLocal(t *testing.T, path string, in, out any) int {
	t.Helper()
	b, _ := json.Marshal(in)
	r := httptest.NewRequest("POST", "http://127.0.0.1:6420"+path, strings.NewReader(string(b)))
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set("X-SC", "1")
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %s", path, w.Body)
		}
	}
	return w.Code
}

func privateFixture(t *testing.T) []string {
	t.Helper()
	isolateShift(t)
	withProjects(t, "tww")
	t.Setenv("USER", "bobsmith")
	work := "/ho" + "me/bobsmith/dq work"
	cfgMu.Lock()
	cfg.WorkDir, cfg.Nickname, cfg.GitHubUser, cfg.GitHubToken = work, "NightOwl_zz99", "bob-gh", "fixture-token-value"
	cfg.InstallID, cfg.LinkCode, cfg.LinkSecret, cfg.APIKey = "installidfixture", "owl-FIXTURE99", "linksecretfixturelinksecretfixt", "fixture-key-1"
	cfg.Projects = []ProjectChoice{{ID: "tww", Enabled: true, GameFile: "My Dump of Wind Waker.rvz"}}
	cfgMu.Unlock()
	stMu.Lock()
	live.Log = []string{"AI-CHAT-TEXT here is my plan"}
	stMu.Unlock()
	lines := []string{
		"2026/12/25 10:00:00 DecompQuest 0.2.0 on http://127.0.0.1:6420/ (data " + work + ")",
		"2026/12/25 10:00:01 secret new message nobody reviewed",
		"2026/12/25 10:01:00 work error: ninja failed: exit status 1",
		"  File \"" + work + "/tools/network.py\", line 3",
		"UNRECOGNISED-CONTINUATION",
		"app.NetworkError: could not open My Dump of Wind Waker.rvz for bobsmith",
		"2026/12/25 10:02:00 work error: the AI session failed. Check sign-in and model access in Settings: AI-CHAT-TEXT",
		"SyntaxError: AI-CHAT-TEXT",
	}
	if err := os.WriteFile(filepath.Join(dataDir, "sparecycles.log"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"bobsmith", "dq work", "NightOwl", "bob-gh", "fixture", "FIXTURE", "Wind Waker", "AI-CHAT-TEXT", "nobody reviewed",
		"UNRECOGNISED", "127.0.0.1", dataDir}
}

func TestDraftHasNothingPrivateAndSendsNothing(t *testing.T) {
	private := privateFixture(t)
	seen := fakeService(t, 201, `{"id":"abcdefgh23456789"}`)
	var d struct {
		Report  report.Report
		Service bool
	}
	shown := "Could not open /ho" + "me/bobsmith/x. The AI session said: the AI session failed. Check sign-in and model access in Settings: AI-CHAT-TEXT"
	if postLocal(t, "/api/report/draft", map[string]string{"error": shown}, &d) != 200 || !d.Service {
		t.Fatalf("%+v", d)
	}
	all, _ := json.Marshal(d.Report)
	for _, p := range private {
		if strings.Contains(string(all), p) {
			t.Errorf("draft contains %q: %s", p, all)
		}
	}
	if d.Report.Project != "tww" || d.Report.Version == "" || d.Report.System == "" ||
		!strings.Contains(d.Report.Log, "ninja failed: exit status 1 | app.NetworkError:") || !strings.Contains(d.Report.Log, "app started") {
		t.Fatalf("draft lost useful parts: %+v", d.Report)
	}
	if r := draftReport(""); r.Error != "" {
		t.Fatalf("an old error was attached to a new complaint: %q", r.Error)
	}
	setLive("waiting", "DecompQuest could not finish this piece. Nothing was handed in.")
	if r := draftReport(""); !strings.HasPrefix(r.Error, "the AI session failed.") {
		t.Fatalf("the error on screen is missing: %q", r.Error)
	}
	postLocal(t, "/api/report/check", d.Report, nil)
	if got := seen(); len(got) != 0 {
		t.Fatalf("something was sent before Send: %+v", got)
	}
}

func TestSendIsExactlyThePreview(t *testing.T) {
	privateFixture(t)
	seen := fakeService(t, 201, `{"id":"abcdefgh23456789"}`)
	edited := report.Report{What: "It stopped, mail bob@example.com", Version: "0.2.0", Error: "Boom"}
	var out struct {
		Changed bool
		Report  report.Report
		Link    string
	}
	postLocal(t, "/api/report/send", edited, &out)
	if !out.Changed || out.Link != "" || out.Report.What != "It stopped, mail [email]" || len(seen()) != 0 {
		t.Fatalf("private text must come back for another look, not be sent: %+v, %d requests", out, len(seen()))
	}
	want, _ := json.Marshal(out.Report)
	out.Changed = false
	if postLocal(t, "/api/report/send", out.Report, &out) != 200 || out.Changed || out.Link != serviceBase()+"/r/abcdefgh23456789" {
		t.Fatalf("%+v", out)
	}
	got := seen()
	if len(got) != 1 || got[0].body != string(want) || got[0].path != "/v1/reports" {
		t.Fatalf("sent %+v, preview was %s", got, want)
	}
	if h := got[0].headers; strings.Contains(h, "Cookie") || strings.Contains(h, "Authorization") || !strings.Contains(h, "User-Agent: DecompQuest\r\n") {
		t.Fatalf("headers give something away: %s", h)
	}
	if list := sentReports(); len(list) != 1 || list[0].Link != out.Link {
		t.Fatalf("%+v", list)
	}
}

func TestReportWithoutAServiceStillWorks(t *testing.T) {
	privateFixture(t)
	old := serviceURL
	t.Cleanup(func() { serviceURL = old })
	r := report.Report{What: "It stopped", Version: "0.2.0", Log: strings.TrimSpace(strings.Repeat("work & more\n", 160))}
	for _, address := range []string{"", "http://example.com", "https://", "ftp://example.com"} {
		if serviceURL = address; serviceBase() != "" {
			t.Fatalf("%q accepted as a service address", address)
		}
	}
	serviceURL = "http://127.0.0.1:1" // nothing listens here
	var fail struct{ Error string }
	if code := postLocal(t, "/api/report/send", r, &fail); code != 502 || !strings.Contains(fail.Error, "copy the report") {
		t.Fatalf("%d %+v", code, fail)
	}
	var check struct{ Text, Github string }
	postLocal(t, "/api/report/check", r, &check)
	if !strings.Contains(check.Text, "What happened: It stopped") || !strings.HasPrefix(check.Github, projectHome+"/issues/new?") ||
		!strings.Contains(check.Github, "happened=It+stopped") || len(check.Github) > 7000 {
		t.Fatalf("%+v", check)
	}
}

func TestReportNeedsControl(t *testing.T) {
	privateFixture(t)
	for _, c := range []struct{ method, path string }{{"GET", "/api/report"}, {"POST", "/api/report/draft"}, {"POST", "/api/report/send"}} {
		r := httptest.NewRequest(c.method, "http://192.0.2.9:6420"+c.path, strings.NewReader("{}"))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("%s %s answered %d to a viewer", c.method, c.path, w.Code)
		}
	}
}

func TestCounterSendsOnlyCountsAndOnlyWhenOn(t *testing.T) {
	privateFixture(t)
	seen := fakeService(t, 200, `{"contributors":3,"verified":40,"accepted":7,"games":{"tww":{"percent":1.5}}}`)
	stMu.Lock()
	st.Pieces = []*Piece{
		{Project: "tww", Status: "accepted", GainPct: 0.25, Function: "secretFn", Title: "AI-CHAT-TEXT"},
		{Project: "tww", Status: "ready", GainPct: 0.5},
		{Project: "tww", Status: "tricky", GainPct: 9},
		{Project: "private-project", Status: "ready", GainPct: 9},
	}
	stMu.Unlock()
	if sendStats() || len(seen()) != 0 {
		t.Fatal("the counter is off, but something was sent")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "counter-id")); err == nil {
		t.Fatal("a counting number was made before opting in")
	}
	cfgMu.Lock()
	cfg.StatsOptIn = true
	cfgMu.Unlock()
	if !sendStats() || !sendStats() {
		t.Fatal("not sent")
	}
	got := seen()
	id := counterID()
	want := `{"id":"` + id + `","projects":{"tww":{"verified":2,"accepted":1,"percent":0.75}}}`
	if len(got) != 2 || got[0].body != want || got[1].body != want || got[0].path != "/v1/counts" {
		t.Fatalf("sent %+v\nwant %s", got, want)
	}
	if len(id) != 32 || strings.Contains(id, cfg.InstallID) {
		t.Fatal(id)
	}
	commMu.Lock()
	c := comm
	commMu.Unlock()
	if !c.Known || c.Helpers != 3 || c.Pieces != 40 || c.Accepted != 7 || c.ByGame["tww"] != 1.5 {
		t.Fatalf("%+v", c)
	}
}

// Hand-in errors name GitHub accounts, and after signing out the app no longer knows which names were its own.
func TestDraftNeverContainsGitHubLogins(t *testing.T) {
	for _, c := range []struct{ name, user, line, keep string }{
		{"signed out", "", "hand-in fsa: GitHub POST repos/alice-real/fsa/git/blobs: 404 Not Found {\"login\":\"alice-real\"}", "hand-in fsa: GitHub answered 404"},
		{"other account", "alice-real", "hand-in fsa: GitHub is signed in as bob-real, but alice-real agreed to send this work", "hand-in fsa: "},
		{"queue", "", "hand-in queue fsa: alice-real said no", "hand-in fsa: "},
		{"work error", "", "work error: GitHub GET repos/alice-real/fsa/pulls: 502 Bad Gateway for alice-real", "502 Bad Gateway"},
		{"own repository", "", "work error: GitHub GET repos/team/fsa/pulls: 502", "repos/team/fsa/pulls: 502"},
	} {
		t.Run(c.name, func(t *testing.T) {
			privateFixture(t)
			projMu.Lock()
			projects = []Project{{ID: "fsa", Repo: "team/fsa"}}
			projMu.Unlock()
			cfgMu.Lock()
			cfg.GitHubUser, cfg.GitHubToken = c.user, ""
			cfgMu.Unlock()
			if err := os.WriteFile(filepath.Join(dataDir, "sparecycles.log"), []byte("2026/12/25 10:00:00 "+c.line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, shown := range []string{"", "Could not hand in: " + c.line, "Signed in to GitHub as bob-real. See https://github.com/alice-real/fsa and alice-real/fsa, alice-real:decompquest/x"} {
				all, _ := json.Marshal(draftReport(shown))
				if strings.Contains(string(all), "alice") || strings.Contains(string(all), "bob-real") {
					t.Errorf("a login is in the draft: %s", all)
				}
				if !strings.Contains(string(all), c.keep) {
					t.Errorf("lost %q: %s", c.keep, all)
				}
			}
		})
	}
}

// The report may have been saved although no answer came back. Saying "nothing was sent" would then be untrue.
func TestLostAnswerIsNotCalledUnsent(t *testing.T) {
	privateFixture(t)
	old := serviceURL
	t.Cleanup(func() { serviceURL = old })
	arrived := 0
	for name, answer := range map[string]http.HandlerFunc{
		"cut off":     func(w http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) },
		"proxy error": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) },
		"half answer": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "500")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, "{")
		},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			arrived++
			answer(w, r)
		}))
		serviceURL = srv.URL
		var out struct{ Error string }
		code := postLocal(t, "/api/report/send", report.Report{What: "It stopped"}, &out)
		srv.Close()
		if code != 502 || strings.Contains(out.Error, "nothing was sent") || !strings.Contains(out.Error, "not known whether") {
			t.Errorf("%s: %d %q", name, code, out.Error)
		}
	}
	if arrived != 3 {
		t.Fatalf("%d requests: a report must not be sent again without the user", arrived)
	}
	serviceURL = "http://127.0.0.1:1"
	var out struct{ Error string }
	postLocal(t, "/api/report/send", report.Report{What: "It stopped"}, &out)
	if !strings.Contains(out.Error, "nothing was sent") {
		t.Errorf("never connected: %q", out.Error)
	}
}
