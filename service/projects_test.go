package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sparecycles/sparecycles/internal/fakehub"
)

const siteAddress = "https://decompquest.com"

func projectService(t *testing.T) (*service, *fakehub.Hub) {
	t.Helper()
	hub := fakehub.New()
	t.Cleanup(hub.Close)
	s, err := newService(t.TempDir(), config{}, map[string]bool{"x": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeFiles(s) })
	s.board.site, s.board.gh, s.board.registry = siteAddress, hub.Client(), "our/registry"
	hub.Add(fakehub.Project("team/quest-decomp", 7))
	return s, hub
}

func ask(s *service, method, path, body, from string) (int, map[string]any, http.Header) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = from + ":1"
	r.Header.Set("Origin", siteAddress)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Header()
}

func TestProjectCheckFillsIn(t *testing.T) {
	s, hub := projectService(t)
	code, out, h := ask(s, "GET", "/v1/projects/check?repo=https://github.com/Team/quest-decomp/tree/main?x=1", "", "1.1.1.1")
	f, _ := out["facts"].(map[string]any)
	if code != 200 || f["game"] != "Demo Quest" || f["console"] != "GameCube" || f["version"] != "GDQE01" || f["region"] != "USA" ||
		f["sha1"] != strings.Repeat("ab", 20) || f["aiPolicy"] != "welcomes" || f["licence"] != "CC0-1.0" || f["guide"] != "CONTRIBUTING.md" || h.Get("Access-Control-Allow-Origin") != siteAddress {
		t.Fatalf("%d %v", code, out)
	}
	n := len(hub.Calls)
	for range 50 { // from memory: no request to GitHub and no limit
		if code, _, _ := ask(s, "GET", "/v1/projects/check?repo=team/quest-decomp", "", "1.1.1.1"); code != 200 {
			t.Fatal(code)
		}
	}
	// The address was written with another capital letter, but it is the same project.
	if len(hub.Calls) != n {
		t.Fatalf("asked GitHub %d more times", len(hub.Calls)-n)
	}
}

func TestProjectCheckOpensNothingElse(t *testing.T) {
	s, hub := projectService(t)
	for _, repo := range []string{"", "team", "http://127.0.0.1/x/y", "https://evil.com/a/b", "https://github.com.evil.com/a/b", "https://github.com@evil.com/a/b",
		"file:///etc/passwd", "../../x", "a/..", "a/b%2f..%2f..", "a/b\nHost: x", "https://github.com/a", "//evil.com/a", strings.Repeat("a", 5000), "a/b c", "<script>/x"} {
		r := httptest.NewRequest("GET", "/v1/projects/check", nil)
		q := r.URL.Query()
		q.Set("repo", repo)
		if code, _, _ := ask(s, "GET", "/v1/projects/check?"+q.Encode(), "", "1.1.1.1"); code != 400 {
			t.Errorf("%q: %d", repo, code)
		}
	}
	if len(hub.Calls) != 0 {
		t.Fatalf("asked for %q", hub.Calls)
	}
}

func TestProjectRules(t *testing.T) {
	s, hub := projectService(t)
	hub.Repos["team/quest-decomp"].Private = true
	if code, _, _ := ask(s, "GET", "/v1/projects/check?repo=team/quest-decomp", "", "1.1.1.1"); code != 404 {
		t.Fatalf("private repository: %d", code)
	}
	for i := 0; i < checksPerHour-1; i++ {
		ask(s, "GET", "/v1/projects/check?repo=no/p"+strings.Repeat("x", i+1), "", "1.1.1.1")
	}
	if code, out, _ := ask(s, "GET", "/v1/projects/check?repo=no/more", "", "1.1.1.1"); code != 429 || out["code"] != "busy" {
		t.Fatalf("%d %v", code, out)
	}
	if code, _, _ := ask(s, "GET", "/v1/projects/check?repo=no/more", "", "2.2.2.2"); code != 404 {
		t.Fatalf("another visitor: %d", code)
	}
	hub.Left = 0
	if code, out, _ := ask(s, "GET", "/v1/projects/check?repo=no/other", "", "2.2.2.2"); code != 503 || out["code"] != "limit" || out["until"] == "" {
		t.Fatalf("%d %v", code, out)
	}

	r := httptest.NewRequest("GET", "/v1/projects/check?repo=a/b", nil)
	r.Header.Set("Origin", "https://evil.com")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("another website was served: %d", w.Code)
	}
	r = httptest.NewRequest("POST", "/v1/reports", strings.NewReader("{}"))
	r.Header.Set("Origin", siteAddress)
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("reports must stay closed to web pages")
	}
	for _, body := range []string{`{"repo":"team/quest-decomp","maxOpen":99}`, `[]`, `{"repo":"` + strings.Repeat("x", 5000) + `"}`} {
		if code, _, _ := ask(s, "POST", "/v1/projects", body, "3.3.3.3"); code < 400 {
			t.Errorf("%.40s: %d", body, code)
		}
	}
}

func TestProjectLife(t *testing.T) {
	s, hub := projectService(t)
	names := func() string {
		_, out, _ := ask(s, "GET", "/v1/projects", "", "9.9.9.9")
		b, _ := json.Marshal(out["repos"])
		return string(b)
	}
	if code, out, _ := ask(s, "POST", "/v1/projects", `{"repo":"https://github.com/team/quest-decomp"}`, "1.1.1.1"); code != 200 || out["state"] != "waiting" {
		t.Fatalf("%d %v", code, out)
	}
	if names() != "[]" { // anyone can send a name; only the team can add the file
		t.Fatal("a name without the team's file reached the listing job")
	}
	file := `{"schema":1}`
	hub.Change("team/quest-decomp", "main", map[string]*string{"decompquest.json": &file})
	s.followOnce(context.Background())
	if names() != `["team/quest-decomp"]` {
		t.Fatal(names())
	}
	if st, _ := s.projectStatus("TEAM/quest-decomp"); st.State != "reading" {
		t.Fatalf("%+v", st)
	}

	reg := fakehub.Project("our/registry", 1)
	hub.Add(reg)
	publish := func(row string) string {
		reg.Branches["main"]["registry/submissions.json"] = fakehub.File{Text: `{"schema":1,"projects":[` + row + `]}`}
		s.followOnce(context.Background())
		r := httptest.NewRequest("GET", "/p/team/quest-decomp", nil)
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		return w.Body.String()
	}
	if page := publish(`{"repo":"team/quest-decomp","state":"listed"}`); !strings.Contains(page, "<h1>Listed</h1>") {
		t.Fatal(page)
	}
	evil := `<script>alert(1)</script>`
	page := publish(`{"repo":"team/quest-decomp","state":"look","reason":"` + evil + `","details":["<img src=x onerror=alert(1)>"]}`)
	if strings.Contains(page, evil) || strings.Contains(page, "<img") || !strings.Contains(page, "Needs a look") || !strings.Contains(page, "&lt;script&gt;") {
		t.Fatal(page)
	}
	hub.Change("team/quest-decomp", "main", map[string]*string{"decompquest.json": nil})
	s.followOnce(context.Background())
	if names() != "[]" {
		t.Fatal("a deleted file is still announced")
	}
	s.now = func() time.Time { return time.Now().Add(keepWaiting + time.Hour) }
	s.followOnce(context.Background())
	if s.board.sent.size() != 0 {
		t.Fatal("old names are kept for ever")
	}
	r := httptest.NewRequest("GET", "/p/no/body", nil)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestProjectFlood(t *testing.T) {
	s, hub := projectService(t)
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		hub.Add(fakehub.Project("team/"+n, int64(100+len(hub.Repos))))
	}
	last := 0
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		last, _, _ = ask(s, "POST", "/v1/projects", `{"repo":"team/`+n+`"}`, "1.1.1.1")
	}
	if last != 429 || s.board.sent.size() != sendsPerDay {
		t.Fatalf("%d, %d kept", last, s.board.sent.size())
	}
	if code, _, _ := ask(s, "POST", "/v1/projects", `{"repo":"team/a"}`, "1.1.1.1"); code != 200 {
		t.Fatalf("asking again about a sent project: %d", code)
	}
}
