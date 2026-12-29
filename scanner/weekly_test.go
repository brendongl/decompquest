package main

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// answers stands in for GitHub: an address without an answer does not exist.
type answers map[string]string

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := a[r.URL.Host+r.URL.Path]
	code := 200
	if !ok {
		code = 404
	} else if body == "refused" {
		code = 403
	}
	return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (a answers) repo(name, readme string, more map[string]any) {
	info := map[string]any{"full_name": name, "default_branch": "main", "description": "Decompilation of a GameCube game"}
	for k, v := range more {
		info[k] = v
	}
	b, _ := json.Marshal(info)
	a["api.github.com/repos/"+name] = string(b)
	a["api.github.com/repos/"+name+"/contents"] = `[{"name":"README.md","path":"README.md","type":"file"}]`
	a["api.github.com/repos/"+name+"/contents/README.md"] = readme
}

func TestWeeklyListKeepsWhatIsListed(t *testing.T) {
	const helped = "The code was written with the help of an LLM."
	hub := answers{}
	hub.repo("team/found", helped, nil)
	hub.repo("team/topic-decomp", helped, map[string]any{"topics": []string{"recompilation"}}) // looks like a port by its topics
	hub.repo("team/silent-decomp", "Matching decompilation.", nil)
	hub.repo("team/refuses-decomp", "We do not accept AI generated code.", nil)
	hub.repo("team/old-decomp", helped, map[string]any{"archived": true})
	hub.repo("team/fork-decomp", helped, map[string]any{"fork": true})
	hub.repo("team/new-name-decomp", helped, nil)
	hub["api.github.com/repos/team/old-name-decomp"] = hub["api.github.com/repos/team/new-name-decomp"] // GitHub redirects
	hub["api.github.com/repos/team/unreadable-decomp"] = "refused"
	hub.repo("other/quest-decomp", helped, nil)

	g := &ghClient{http: &http.Client{Transport: hub}}
	entry := func(id, repo string) *Project {
		return &Project{ID: id, Repo: repo, Game: "Listed " + id, Console: "GameCube", Version: "GQSE01", Region: "USA", AIPolicy: "assisted", Supported: true, Pin: strings.Repeat("a", 40)}
	}
	var results []scanResult
	var listed []*Project
	for _, p := range []*Project{entry("topic", "team/topic-decomp"), entry("silent", "team/silent-decomp"), entry("refuses", "team/refuses-decomp"),
		entry("old", "team/old-decomp"), entry("gone", "team/gone-decomp"), entry("quest", "team/fork-decomp"), entry("renamed", "team/old-name-decomp"),
		entry("unreadable", "team/unreadable-decomp")} {
		results, listed = append(results, g.scan(repoInfo{FullName: p.Repo}, true)), append(listed, p)
	}
	for _, repo := range []string{"team/new-name-decomp", "other/quest-decomp"} { // what the search returned
		results, listed = append(results, g.scan(repoInfo{FullName: repo}, false)), append(listed, nil)
	}
	ps, removed := weekly(results, listed)

	got := map[string]Project{}
	for _, p := range ps {
		got[p.ID] = p
	}
	if len(got) != len(ps) || len(ps) != 6 {
		t.Fatalf("%d projects, %d ids: %+v", len(ps), len(got), ps)
	}
	for _, id := range []string{"topic", "unreadable"} {
		if i := map[string]int{"topic": 0, "unreadable": 7}[id]; !reflect.DeepEqual(got[id], *listed[i]) {
			t.Errorf("%s changed without a reason: %+v", id, got[id])
		}
	}
	if p := got["silent"]; p.Supported || p.AIPolicy != "unconfirmed" || p.Pin == "" || p.Game != "Listed silent" {
		t.Errorf("a project that no longer mentions AI stays visible but cannot be started: %+v", p)
	}
	if p := got["renamed"]; p.Repo != "team/new-name-decomp" || p.Pin == "" {
		t.Errorf("renamed: %+v", p)
	}
	if p := got["quest"]; p.Repo != "team/fork-decomp" || p.Pin == "" || p.Game != "Listed quest" || p.Version != "GQSE01" || p.Region != "USA" || p.Branch != "main" {
		t.Errorf("a listed fork keeps its id, name, version and pin: %+v", p)
	}
	if p := got["other-quest"]; p.Repo != "other/quest-decomp" || p.Pin != "" {
		t.Errorf("a new project must not take a listed id: %+v", got)
	}
	why := strings.Join(removed, "\n")
	if len(removed) != 3 || !strings.Contains(why, "refuses (team/refuses-decomp): refuses AI") || !strings.Contains(why, "old (team/old-decomp): archived") ||
		!strings.Contains(why, "gone (team/gone-decomp): not found") {
		t.Errorf("removed:\n%s", why)
	}
}

func TestPortedOrDecompiledWithAnLLMCountsAsAIHelp(t *testing.T) {
	p := classify("team/quest", map[string]string{"README.md": "Since then, new code has been ported or decompiled with the help of an LLM, then reviewed."}, nil)
	if p.Kind != "assisted" {
		t.Fatalf("%+v", p)
	}
	if p := classify("team/quest", map[string]string{"README.md": "Everything was decompiled by hand, without an LLM."}, nil); p.Kind == "assisted" || p.Kind == "welcomes" {
		t.Fatalf("%+v", p)
	}
}
