// Command scanner builds registry/projects.json: the public list of decompilation projects Spare Cycles
// may offer. A project is listed only if its own docs welcome AI contributions, or the repo is clearly
// AI-assisted (agent briefs such as AGENTS.md / CLAUDE.md). Any repo whose docs refuse AI/LLM work is
// dropped. Only decomp-toolkit (dtk) template projects are marked supported in
// the public feed: older clients must not execute newer adapter recipes.
//
//	GITHUB_TOKEN=$(gh auth token) go run ./scanner -out registry/projects.json
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/projcheck"
	"github.com/sparecycles/sparecycles/internal/recipes"
)

// Project must match app/project.go exactly.
type Project struct {
	ID           string  `json:"id"`
	Game         string  `json:"game"`
	Console      string  `json:"console"`
	Region       string  `json:"region"`
	Repo         string  `json:"repo"`
	Branch       string  `json:"branch"`
	LastActivity string  `json:"lastActivity,omitempty"`
	Version      string  `json:"version"`
	Revision     string  `json:"revision,omitempty"`
	Emoji        string  `json:"emoji"`
	Color        string  `json:"color"`
	AIPolicy     string  `json:"aiPolicy"`
	AIEvidence   string  `json:"aiEvidence"`
	ProgressPct  float64 `json:"progressPct"`
	Template     string  `json:"template"`
	Supported    bool    `json:"supported"`
	SupportNote  string  `json:"supportNote,omitempty"`
	Report       string  `json:"report"`
	OrigDir      string  `json:"origDir"`
	DolPath      string  `json:"dolPath"`
	SHA1         string  `json:"sha1"`
	Gate         string  `json:"gate"`
	Rules        string  `json:"rules"`
	Finished     bool    `json:"finished"`
	Pin          string  `json:"pin,omitempty"`    // build this exact commit: its build scripts were checked
	Review       string  `json:"review,omitempty"` // why a submitted project is not workable yet
}

// Seed repos are always checked (they still have to pass the AI-policy rules).
var seeds = []string{
	"sh1ftmaker/fsa",
	"zeldaret/tp", "zeldaret/tww", "zeldaret/ss", "zeldaret/oot", "zeldaret/mm",
	"doldecomp/melee", "doldecomp/sms", "doldecomp/mkdd",
	"projectPiki/pikmin2", "projectPiki/pikmin",
	"SMGCommunity/Petari",
	"pmret/papermario",
	"Ketbome/gh3-decomp",
	"chasem-dev/sms-english",       // independent AI-assisted fork; GitHub marks it as a fork
	"Teraunce/Gex64Decomp",         // independently reviewed AI-assisted fork, not the parent project's policy
	"ensapra/champions-of-norrath", // decompdecomp save with a reviewed adapter
}

var searchQueries = []string{
	"topic:decompilation",
	"topic:decomp",
	"topic:matching-decompilation",
	"topic:decompilation topic:gamecube",
	"topic:decompilation topic:wii",
	"topic:dtk",
	"decomp-toolkit in:readme",
}

// ---------- GitHub client ----------

type ghClient struct {
	token string
	http  *http.Client
	mu    sync.Mutex
	calls int
	fails []string // URLs that failed for reasons other than 404 (rate limit, 5xx, network)
	index map[string]*decompDev
}

func (g *ghClient) fail(u string, why string) {
	g.mu.Lock()
	g.fails = append(g.fails, u+" ("+why+")")
	g.mu.Unlock()
}

// failedFor reports whether any request about repo failed, so a half-read repo is never judged.
func (g *ghClient) failedFor(repo string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, f := range g.fails {
		if strings.Contains(f, "/repos/"+repo+"/") || strings.Contains(f, "/repos/"+repo+" ") {
			out = append(out, f)
		}
	}
	return out
}

func (g *ghClient) do(u string, accept string) ([]byte, int, error) {
	for attempt := 0; ; attempt++ {
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", "SpareCycles-scanner")
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if g.token != "" && strings.HasPrefix(u, "https://api.github.com/") {
			req.Header.Set("Authorization", "Bearer "+g.token)
		}
		g.mu.Lock()
		g.calls++
		g.mu.Unlock()
		resp, err := g.http.Do(req)
		if err != nil {
			if attempt < 2 {
				time.Sleep(2 * time.Second)
				continue
			}
			g.fail(u, err.Error())
			return nil, 0, err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		limited := resp.StatusCode == 429 || (resp.StatusCode == 403 && (resp.Header.Get("X-RateLimit-Remaining") == "0" ||
			resp.Header.Get("Retry-After") != "" || strings.Contains(strings.ToLower(string(b)), "rate limit")))
		if limited && attempt >= 3 {
			g.fail(u, "rate limited")
			return b, resp.StatusCode, fmt.Errorf("rate limited")
		}
		if limited {
			wait := 20 * time.Second
			if s, _ := strconv.Atoi(resp.Header.Get("Retry-After")); s > 0 {
				wait = time.Duration(s) * time.Second
			} else if reset, _ := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); reset > 0 && resp.Header.Get("X-RateLimit-Remaining") == "0" {
				wait = time.Until(time.Unix(reset, 0)) + 2*time.Second
			}
			if wait > 10*time.Minute {
				g.fail(u, "rate limited")
				return b, resp.StatusCode, fmt.Errorf("rate limited for %v", wait)
			}
			log.Printf("rate limited, waiting %v", wait.Round(time.Second))
			time.Sleep(wait)
			continue
		}
		if resp.StatusCode >= 500 && attempt < 2 {
			time.Sleep(3 * time.Second)
			continue
		}
		if resp.StatusCode >= 500 && strings.HasPrefix(u, "https://api.github.com/") {
			g.fail(u, resp.Status)
		}
		return b, resp.StatusCode, nil
	}
}

func (g *ghClient) api(path string, out any) error {
	b, code, err := g.do("https://api.github.com/"+path, "application/vnd.github+json")
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("%s: HTTP %d", path, code)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// file returns a repo file's text ("" if missing).
func (g *ghClient) file(repo, ref, p string) string {
	b, code, err := g.do("https://api.github.com/repos/"+repo+"/contents/"+escPath(p)+"?ref="+url.QueryEscape(ref), "application/vnd.github.raw")
	if err != nil || code != 200 {
		return ""
	}
	return string(b)
}

type entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"`
}

func (g *ghClient) list(repo, ref, dir string) []entry {
	var es []entry
	p := "repos/" + repo + "/contents"
	if dir != "" {
		p += "/" + escPath(dir)
	}
	if g.api(p+"?ref="+url.QueryEscape(ref), &es) != nil {
		return nil
	}
	return es
}

func escPath(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

// decomp.fun is the maintained public directory of matching game
// decompilations. GitHub search is still useful for projects too new to be
// listed there, but the directory keeps quiet and zero-star projects from
// disappearing from our scan.
func (g *ghClient) decompFunRepos() ([]repoInfo, error) {
	var index struct {
		Projects []struct {
			Owner     string `json:"owner"`
			Repo      string `json:"repo"`
			Name      string `json:"name"`
			GameTitle string `json:"game_title"`
			Archived  bool   `json:"archived"`
			Platform  struct {
				Key string `json:"key"`
			} `json:"platform"`
			Versions []struct {
				ID                string  `json:"id"`
				Default           bool    `json:"default"`
				DecompiledPercent float64 `json:"decompiled_percent"`
				LinkedPercent     float64 `json:"linked_percent"`
			} `json:"versions"`
		} `json:"projects"`
	}
	b, code, err := g.do("https://decomp.fun/v1/projects.json", "application/json")
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("decomp.fun: HTTP %d", code)
	}
	if err := json.Unmarshal(b, &index); err != nil {
		return nil, fmt.Errorf("decomp.fun: %w", err)
	}
	var out []repoInfo
	if g.index == nil {
		g.index = map[string]*decompDev{}
	}
	for _, p := range index.Projects {
		if p.Owner == "" || p.Repo == "" {
			continue
		}
		full := p.Owner + "/" + p.Repo
		d := &decompDev{Name: p.GameTitle, Platform: p.Platform.Key}
		if d.Name == "" {
			d.Name = p.Name
		}
		for _, v := range p.Versions {
			if v.Default || d.DefaultVersion == "" {
				d.DefaultVersion = v.ID
				d.Measures.MatchedCodePercent = v.DecompiledPercent
				d.Measures.CompleteCodePercent = v.LinkedPercent
			}
			if v.Default {
				break
			}
		}
		g.index[strings.ToLower(full)] = d
		out = append(out, repoInfo{FullName: full, Archived: p.Archived})
	}
	return out, nil
}

// unbaked.games covers projects that are not yet in the matching-progress
// directory, including AI-assisted forks with ordinary repository names. We
// only use it for discovery; each repository's own files still decide whether
// it may appear in Spare Cycles.
func (g *ghClient) unbakedRepos() ([]repoInfo, error) {
	if g.index == nil {
		g.index = map[string]*decompDev{}
	}
	var games struct {
		Games []struct {
			Platform   string   `json:"platform"`
			Methods    []string `json:"methods"`
			Toolchains []string `json:"toolchains"`
			JSON       string   `json:"json"`
		} `json:"games"`
	}
	b, code, err := g.do("https://unbaked.games/api/games.json", "application/json")
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("unbaked.games: HTTP %d", code)
	}
	if err := json.Unmarshal(b, &games); err != nil {
		return nil, fmt.Errorf("unbaked.games: %w", err)
	}
	seen := map[string]bool{}
	var out []repoInfo
	var failures []string
	for _, game := range games.Games {
		if game.Platform != "GameCube" && game.Platform != "Wii" {
			continue
		}
		if !hasText(game.Methods, "Matching decomp") && !hasText(game.Methods, "AI-assisted decomp") {
			continue
		}
		if !hasText(game.Toolchains, "decomp-toolkit") || game.JSON == "" {
			continue
		}
		var detail struct {
			Title    string `json:"title"`
			Platform string `json:"platform"`
			Projects []struct {
				URL       string   `json:"url"`
				Methods   []string `json:"methods"`
				Toolchain string   `json:"toolchain"`
				Archived  bool     `json:"archived"`
				Progress  *struct {
					Version             string  `json:"version"`
					MatchedCodePercent  float64 `json:"matched_code_percent"`
					CompleteCodePercent float64 `json:"complete_code_percent"`
				} `json:"progress"`
			} `json:"projects"`
		}
		body, status, err := g.do(game.JSON, "application/json")
		if err != nil || status != http.StatusOK {
			failures = append(failures, game.JSON)
			continue
		}
		if err := json.Unmarshal(body, &detail); err != nil {
			failures = append(failures, game.JSON)
			continue
		}
		for _, p := range detail.Projects {
			if !hasText(p.Methods, "Matching decomp") && !hasText(p.Methods, "AI-assisted decomp") {
				continue
			}
			if !strings.Contains(strings.ToLower(p.Toolchain), "decomp-toolkit") && !strings.Contains(strings.ToLower(p.Toolchain), "dtk") {
				continue
			}
			repo := githubRepoURL(p.URL)
			key := strings.ToLower(repo)
			if repo == "" || seen[key] {
				continue
			}
			seen[key] = true
			if g.index[key] == nil {
				d := &decompDev{Name: detail.Title, DefaultVersion: ""}
				if detail.Platform == "GameCube" {
					d.Platform = "gc"
				} else if detail.Platform == "Wii" {
					d.Platform = "wii"
				}
				if p.Progress != nil {
					d.DefaultVersion = p.Progress.Version
					d.Measures.MatchedCodePercent = p.Progress.MatchedCodePercent
					d.Measures.CompleteCodePercent = p.Progress.CompleteCodePercent
				}
				g.index[key] = d
			}
			out = append(out, repoInfo{FullName: repo, Archived: p.Archived})
		}
	}
	if len(failures) > 0 {
		return nil, fmt.Errorf("%d game records could not be read (first: %s)", len(failures), failures[0])
	}
	return out, nil
}

func hasText(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func githubRepoURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "github.com") {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
}

// ---------- candidates ----------

func (g *ghClient) search(minStars int, since string) []repoInfo {
	seen := map[string]bool{}
	var out []repoInfo
	for _, q := range searchQueries {
		full := fmt.Sprintf("%s stars:>=%d pushed:>=%s fork:false archived:false", q, minStars, since)
		for page := 1; page <= 3; page++ {
			var res struct {
				Items []repoInfo `json:"items"`
			}
			v := url.Values{"q": {full}, "per_page": {"100"}, "page": {strconv.Itoa(page)}, "sort": {"stars"}}
			if err := g.api("search/repositories?"+v.Encode(), &res); err != nil {
				log.Printf("search %q: %v", q, err)
				break
			}
			for _, r := range res.Items {
				k := strings.ToLower(r.FullName)
				if !seen[k] {
					seen[k] = true
					out = append(out, r)
				}
			}
			if len(res.Items) < 100 {
				break
			}
			time.Sleep(2500 * time.Millisecond) // search API: 30 requests/minute
		}
	}
	return out
}

// ---------- per-repo scan ----------

type scanResult struct {
	P      *Project
	Repo   string
	Reason string
	Failed bool
	Over   bool // read in this run: gone, archived or refusing AI help. Only this takes a listed project away.
}

const noPolicy = "no AI policy found"

// settle decides about a project that is listed already. What the search returns and what a name looks like change from
// week to week, so neither takes it off the list. The second result says why it leaves.
func settle(r scanResult, old Project) (*Project, string) {
	switch {
	case r.Over:
		return nil, r.Reason
	case r.P != nil:
		p := *r.P
		p.ID = old.ID                                             // people's settings and saved work use it, also after a rename
		p.Game, p.Emoji, p.Color = old.Game, old.Emoji, old.Color // names on the list were put right by hand
		if p.Version == "" {
			p.Version, p.Region = old.Version, old.Region
		}
		if p.Template == old.Template {
			p.Pin = old.Pin // only the hourly listing job moves or removes pins
		}
		return &p, ""
	}
	old.Repo = r.Repo // the new name, if GitHub gave one
	if r.Reason == noPolicy && old.AIPolicy != "unconfirmed" {
		old.AIPolicy, old.Supported = "unconfirmed", false
		old.AIEvidence = "The project's pages no longer say anything about AI help."
		old.SupportNote = "This project's pages no longer say whether AI help is welcome, so DecompQuest will not start work here."
	}
	return &old, ""
}

var policyRank = map[string]int{"welcomes": 2, "assisted": 1}

// weekly puts the scanned projects together. listed holds the entry each result has on the list now, or nil.
func weekly(results []scanResult, listed []*Project) (ps []Project, removed []string) {
	usedRepo, used := map[string]bool{}, map[string]bool{}
	for _, old := range listed {
		if old != nil {
			used[old.ID] = true
		}
	}
	for i, r := range results {
		p := r.P
		if old := listed[i]; old != nil {
			var why string
			if p, why = settle(r, *old); p == nil {
				removed = append(removed, old.ID+" ("+old.Repo+"): "+why)
			}
		}
		if p == nil || usedRepo[strings.ToLower(p.Repo)] {
			continue // GitHub redirects renamed repositories to the same canonical repo.
		}
		usedRepo[strings.ToLower(p.Repo)] = true
		ps = append(ps, *p)
	}
	sort.SliceStable(ps, func(i, j int) bool {
		rank := func(p Project) int {
			if p.Supported && !p.Finished {
				return 0
			}
			if !p.Finished {
				return 1
			}
			return 2
		}
		if rank(ps[i]) != rank(ps[j]) {
			return rank(ps[i]) < rank(ps[j])
		}
		if a, b := policyRank[ps[i].AIPolicy], policyRank[ps[j].AIPolicy]; a != b {
			return a > b
		}
		return strings.ToLower(ps[i].Game) < strings.ToLower(ps[j].Game)
	})
	for i := range ps {
		if ps[i].ID == "" {
			ps[i].ID = freeID(ps[i].Repo, used)
		}
	}
	return ps, removed
}

type decompDev struct {
	Name           string `json:"name"`
	Platform       string `json:"platform"`
	DefaultVersion string `json:"default_version"`
	Measures       struct {
		MatchedCodePercent  float64 `json:"matched_code_percent"`
		CompleteCodePercent float64 `json:"complete_code_percent"`
	} `json:"measures"`
}

func (g *ghClient) decompDev(repo string) *decompDev {
	if d := g.index[strings.ToLower(repo)]; d != nil {
		copy := *d
		return &copy
	}
	b, code, err := g.do("https://decomp.dev/"+repo+".json", "application/json")
	if err != nil || code != 200 {
		return nil
	}
	var d decompDev
	if json.Unmarshal(b, &d) != nil || d.Name == "" {
		return nil
	}
	return &d
}

func (g *ghClient) scan(r repoInfo, isSeed bool) scanResult {
	res := scanResult{Repo: r.FullName}
	if r.DefaultBranch == "" {
		var full repoInfo
		if err := g.api("repos/"+r.FullName, &full); err != nil {
			res.Reason = "not found: " + err.Error()
			res.Failed = len(g.failedFor(r.FullName)) > 0 || !strings.Contains(err.Error(), "HTTP 404")
			res.Over = !res.Failed
			return res
		}
		r = full
		res.Repo = r.FullName
	}
	if r.Archived {
		res.Reason, res.Over = "archived", true
		return res
	}
	if r.Fork && !isSeed {
		res.Reason = "fork"
		return res
	}
	repo, ref := r.FullName, r.DefaultBranch
	root := g.list(repo, ref, "")
	has := map[string]entry{}
	for _, e := range root {
		has[strings.ToLower(e.Name)] = e
	}

	// docs to read for the AI policy
	docs := map[string]string{}
	var agentFiles []string
	addDoc := func(p string) {
		if t := g.file(repo, ref, p); t != "" {
			docs[p] = t
		}
	}
	for _, e := range root {
		ln := strings.ToLower(e.Name)
		if e.Type != "file" {
			if ln == ".claude" || ln == ".cursor" {
				agentFiles = append(agentFiles, e.Name+"/")
			}
			continue
		}
		switch {
		case strings.HasPrefix(ln, "readme"), strings.HasPrefix(ln, "contributing"), ln == "agents.md", ln == "claude.md", ln == "gemini.md", ln == "ai_policy.md", ln == "provenance.md", ln == "decomp_status.md":
			addDoc(e.Path)
		case ln == ".cursorrules":
			agentFiles = append(agentFiles, e.Name)
		}
		if ln == "agents.md" || ln == "claude.md" || ln == "gemini.md" {
			agentFiles = append(agentFiles, e.Name)
		}
	}
	if _, ok := has[".github"]; ok {
		for _, e := range g.list(repo, ref, ".github") {
			ln := strings.ToLower(e.Name)
			if e.Type == "file" && (strings.HasSuffix(ln, ".md") || strings.HasSuffix(ln, ".txt")) {
				addDoc(e.Path)
				if ln == "copilot-instructions.md" {
					agentFiles = append(agentFiles, e.Path)
				}
			}
			if e.Type == "dir" && ln == "pull_request_template" {
				for _, f := range g.list(repo, ref, e.Path) {
					addDoc(f.Path)
				}
			}
		}
	}
	if d, ok := has["docs"]; ok && d.Type == "dir" {
		for _, e := range g.list(repo, ref, "docs") {
			if ln := strings.ToLower(e.Name); e.Type == "file" && (strings.HasPrefix(ln, "contributing") || strings.HasPrefix(ln, "agent")) {
				addDoc(e.Path)
				if strings.HasPrefix(ln, "agent") {
					agentFiles = append(agentFiles, e.Path)
				}
			}
		}
	}

	if f := g.failedFor(repo); len(f) > 0 {
		res.Reason, res.Failed = "could not read the repo: "+f[0], true
		return res
	}
	pol := classify(repo, docs, agentFiles)
	if pol.Kind == "banned" {
		res.Reason, res.Over = "refuses AI: "+strings.Join(pol.Bans, " | "), true
		return res
	}
	if pol.Kind == "none" {
		res.Reason = noPolicy
		return res
	}

	dd := g.decompDev(repo)
	p := &Project{Repo: repo, Branch: ref, AIPolicy: pol.Kind, AIEvidence: pol.Evidence, LastActivity: r.PushedAt}
	if f, ok := has["contributing.md"]; ok {
		p.Rules = f.Name
	} else if _, ok := docs[".github/CONTRIBUTING.md"]; ok {
		p.Rules = ".github/CONTRIBUTING.md"
	}

	// decomp-toolkit template?
	if cf, ok := has["configure.py"]; ok && cf.Type == "file" {
		if c, ok := has["config"]; ok && c.Type == "dir" {
			g.fillDTK(p, dd)
		}
	}

	// game, console, progress
	if dd != nil {
		p.Game = html.UnescapeString(dd.Name)
		if p.Version == "" {
			p.Version = dd.DefaultVersion
		}
		p.Console = platformName(dd.Platform)
		p.ProgressPct = round2(dd.Measures.MatchedCodePercent)
		p.Finished = dd.Measures.MatchedCodePercent >= 99.995 || dd.Measures.CompleteCodePercent >= 99.995
	}
	readme := ""
	for n, t := range docs {
		if strings.HasPrefix(strings.ToLower(n), "readme") {
			readme = t
		}
	}
	if p.Game == "" {
		p.Game = gameName(r, readme)
	}
	if p.Console == "" {
		p.Console = guessConsole(r, readme, p.Version)
	}
	if p.ProgressPct == 0 {
		p.ProgressPct = g.badgeProgress(readme)
	}
	if p.Version == "" {
		if m := serialRe.FindStringSubmatch(r.Description + " " + firstProse(readme)); m != nil {
			p.Version = m[1] + "-" + m[2]
		}
	}
	if p.Region == "" {
		p.Region = regionFromVersion(p.Version)
	}
	if p.Console == "" {
		res.Reason = "can't tell which console (not a game decomp?)"
		return res
	}
	if !looksLikeGameDecomp(r, dd, p) {
		res.Reason = "doesn't look like a game decompilation (tool/library?)"
		return res
	}
	if !p.Supported {
		switch p.Console {
		case "GameCube", "Wii":
			p.SupportNote = "This project uses a different build or checking setup. DecompQuest cannot safely verify its work yet."
		default:
			p.SupportNote = p.Console + " build and checking support has not been added yet."
		}
	}
	applyReviewedCatalogueDetails(p)
	p.Emoji, p.Color = styleFor(p.Game, p.Console)
	res.P = p
	return res
}

// applyReviewedCatalogueDetails annotates identities reviewed by the app's
// maintainers, after the scanner's policy and game checks. The public registry
// remains safe for older clients whose only availability gate is Supported.
// Only a newer application with a compiled, reviewed adapter may enable these
// recipes after checking its host, policy and original-game prerequisites.
func applyReviewedCatalogueDetails(p *Project) {
	if strings.EqualFold(p.Repo, "MatBourgon/Gex64Decomp") {
		// The saved scan mistook a link to another author's AI-assisted
		// fork for this project's own policy. Keep the existing discovery
		// visible but unavailable until its own policy is established.
		p.Supported, p.Template = false, ""
		if p.AIPolicy == "banned" {
			return // never replace an explicit prohibition with uncertainty
		}
		p.AIPolicy = "unconfirmed"
		p.AIEvidence = "README links a separate AI-assisted fork; this project's own acceptance of AI contributions has not been established."
		p.SupportNote = "This project's README links someone else's AI-assisted fork. That does not confirm this project accepts AI contributions, so DecompQuest will not start work here."
		return
	}
	if p.AIPolicy != "welcomes" && p.AIPolicy != "assisted" {
		return
	}
	if r, ok := recipes.Lookup(p.Repo); ok {
		p.Console, p.Version, p.Region = r.Console, r.Version, r.Region
		p.Template, p.DolPath, p.SHA1, p.Report = r.ID, r.Input, r.InputSHA1, r.Report
		p.OrigDir = filepath.ToSlash(filepath.Dir(r.Input))
		if p.OrigDir == "." {
			p.OrigDir = ""
		}
		p.Revision, p.Gate = "", ""
		p.Supported = false
		p.SupportNote = "A newer DecompQuest includes a Linux x86-64 / Docker adapter for this project. Update the app; it must verify your own game file and pass a clean build before starting AI work."
		if strings.EqualFold(p.Repo, "Teraunce/Gex64Decomp") {
			p.AIEvidence = gexForkAIEvidence
		}
	}
	switch strings.ToLower(p.Repo) {
	case "ensapra/champions-of-norrath":
		p.Game, p.Console, p.Version, p.Region = "Champions of Norrath", "PS2", "SLUS_205.65", "USA"
		p.Template, p.DolPath, p.SHA1 = "decompdecomp", "game.path", "89fc400cf533d3eacca4264c8c315ad30d9fd735"
		p.OrigDir, p.Report, p.Gate, p.Supported = "", "", "", false
		p.SupportNote = "A newer DecompQuest supports this project on Linux x86-64. Update the app and add your own disc image."
	case "matty45/crackdown2-decomp":
		p.Console, p.Supported = "Xbox 360", false
		p.SupportNote = "This project needs Windows, your own Xbox 360 XDK 9328 compiler and the TU5 game executable. DecompQuest has not verified its custom build and checking workflow yet."
	case "g-guthrie/topspin4-decomp":
		p.Console, p.Supported = "Xbox 360", false
		p.SupportNote = "This project needs your own Xbox 360 compiler and Swing game module. It checks individual compiled objects but does not yet rebuild the full game module; DecompQuest needs a separate verified checking adapter."
	case "freeqaz/rb3-xenon":
		p.Console, p.Supported = "Xbox 360", false
		p.SupportNote = "This project needs its Xbox 360 compiler, TU5 game executable, several companion tool repositories and native-build checks. DecompQuest has not verified that complete workflow yet."
	case "surreptitiousresearch/halocea":
		p.Console, p.Supported = "Xbox 360", false
		p.Game = "Halo: Combat Evolved Anniversary (research corpus)"
		p.SupportNote = "This is a research reference, not a byte-matching game project. Its source is not intended to rebuild the original exactly, so DecompQuest cannot count verified matching work here."
	case "freeqaz/rb3", "nkhoit/fzgx", "rayanht/fzgx", "zcanann/ffcc-decomp", "mitsevox/n100f", "natebag/sims2decomp",
		"daftblazer/bustin-out-decomp", "sabishii-bit/gauntlet-dark-legacy-decompilation":
		// Tried with the original discs on 2026-12-25 (Gauntlet: from reading its scripts). Each needs a
		// step or tool of its own before "configure.py" and ninja work. Remove a line once it builds.
		p.Supported = false
		p.SupportNote = "This project needs an extra setup step that DecompQuest does not do yet."
	case "grien25/sdwiidecomp", "jeejfaafq1-deu/shsm-decomp":
		p.Supported = false
		p.SupportNote = "This project's build scripts do not run at the moment."
	case "persecom/fepor-decomp":
		p.Supported = false
		p.SupportNote = "This project's page on GitHub is gone."
	case "scarface-decomp/scarface_decomp":
		p.Console, p.Supported = "Xbox", false
		p.SupportNote = "This project mainly targets PC, with Xbox and PS2 work alongside it. It needs your own compiler and game files, plus a custom local verification adapter that DecompQuest has not tested yet."
	}
}

var preferredVersions = map[string]string{
	// This fork's configure.py retains upstream's Japanese default, but its own
	// README names the North American build as the main target.
	"chasem-dev/sms-english": "GMSE01",
}

func (g *ghClient) fillDTK(p *Project, dd *decompDev) {
	repo, ref := p.Repo, p.Branch
	conf := g.file(repo, ref, "configure.py")
	readme := g.file(repo, ref, "README.md")
	if readme == "" {
		readme = g.file(repo, ref, "readme.md")
	}
	if !strings.Contains(conf, "objdiff") {
		return
	}
	var dirs []string
	for _, e := range g.list(repo, ref, "config") {
		if e.Type == "dir" {
			dirs = append(dirs, e.Name)
		}
	}
	other := ""
	if dd != nil {
		other = dd.DefaultVersion
	}
	d, ok := projcheck.ReadDTK(conf, readme, dirs, preferredVersions[strings.ToLower(repo)], other,
		func(path string) string { return g.file(repo, ref, path) })
	if !ok {
		return
	}
	p.Template, p.Supported = "dtk", true
	p.Version, p.Revision, p.SHA1, p.DolPath, p.OrigDir, p.Report = d.Version, d.Revision, d.SHA1, d.DolPath, d.OrigDir, d.Report
	if g.file(repo, ref, "tools/gate.py") != "" {
		p.Gate = "python3 tools/gate.py"
	}
}

var notGame = regexp.MustCompile(`(?i)\b(toolkit|toolchain|tool|tools|plugin|decompiler|library|framework|sdk|disassembler|template|utility|utilities|skills?|awesome|list of|compiler)\b`)

var (
	decompWord    = regexp.MustCompile(`(?i)decomp|disassembl|matching`)
	notDecompName = regexp.MustCompile(`(?i)recomp|port|android|anbernic|remake|reimagin|\bmods?\b|\bromhack\b|\bdecomp[-_ ]?kit\b|decompilations?[-_ ]?list|workbench|awesome|skills|buddy|trending|plugins?|portal`)
	notDecompDesc = regexp.MustCompile(`(?i)\brecompil|\bpc port\b|\bport of\b|\bsource port\b|\bported to\b|reimplementation`)
)

func looksLikeGameDecomp(r repoInfo, dd *decompDev, p *Project) bool {
	name := r.FullName[strings.Index(r.FullName, "/")+1:]
	if notDecompName.MatchString(name+" "+strings.Join(r.Topics, " ")) || notDecompDesc.MatchString(r.Description) {
		return false
	}
	if dd != nil {
		return true
	}
	if !decompWord.MatchString(name + " " + r.Description + " " + strings.Join(r.Topics, " ")) {
		return false
	}
	return p.Supported || !notGame.MatchString(r.Description)
}

var (
	endpointRe = regexp.MustCompile(`img\.shields\.io/endpoint\?url=([^&"')\s]+)`)
	badgeLabel = regexp.MustCompile(`(?i)code|match|progress|decomp|complete`)
	pctRe      = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%`)
)

// badgeProgress reads a shields.io endpoint badge linked from the README (prefers a "code" badge).
func (g *ghClient) badgeProgress(readme string) float64 {
	ms := endpointRe.FindAllStringSubmatch(readme, -1)
	sort.SliceStable(ms, func(i, j int) bool {
		return strings.Contains(strings.ToLower(ms[i][1]), "code") && !strings.Contains(strings.ToLower(ms[j][1]), "code")
	})
	for _, m := range ms {
		u, err := url.QueryUnescape(m[1])
		if err != nil || !strings.HasPrefix(u, "https://") {
			continue
		}
		b, code, err := g.do(u, "application/json")
		if err != nil || code != 200 {
			continue
		}
		var bj struct {
			Label   string `json:"label"`
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &bj) != nil || !badgeLabel.MatchString(bj.Label+" "+u[strings.LastIndex(u, "/")+1:]) {
			continue
		}
		if pm := pctRe.FindStringSubmatch(bj.Message); pm != nil {
			f, _ := strconv.ParseFloat(pm[1], 64)
			if f >= 0 && f <= 100 {
				return round2(f)
			}
		}
	}
	return 0
}

// ---------- main ----------

func main() {
	out := flag.String("out", "registry/projects.json", "output file")
	seedOnly := flag.Bool("seed-only", false, "only check the built-in seed list (no GitHub search)")
	minStars := flag.Int("min-stars", 0, "minimum stars for GitHub search results")
	months := flag.Int("active-months", 24, "search: only repos pushed within this many months")
	verbose := flag.Bool("v", false, "log why each repo was skipped")
	allowPartial := flag.Bool("allow-partial", false, "write the list even if some repos could not be read")
	submitted := flag.String("submissions", "", "only refresh submitted projects; an https address or a file with their names")
	start := flag.Bool("starting-points", false, "with -submissions, once: also pin projects whose scripts nobody checked, as they are today")
	python := flag.String("python", "python3", "Python for the build-script check")
	scripts := flag.String("scripts", "", "only save one project's build scripts for a review, into the folder -out; never runs them")
	version := flag.String("version", "", "with -scripts: the game version")
	expect := flag.String("expect", "", "with -scripts: the hash that asks for a review")
	before := flag.String("before", "", "with -scripts: the last approved commit")
	flag.Parse()

	if *scripts != "" {
		if err := collect(context.Background(), projcheck.NewGitHub(os.Getenv("GITHUB_TOKEN")), *python, *scripts, *version, *expect, *before, *out); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *submitted != "" {
		names, err := submittedNames(*submitted)
		if err != nil { // projects already listed are still read again: a pause must not wait for our server
			log.Printf("no new names: %v", err)
		}
		l := lister{start: *start, gh: projcheck.NewGitHub(os.Getenv("GITHUB_TOKEN")), python: *python, root: "."}
		if err := l.run(context.Background(), names); err != nil {
			log.Fatal(err)
		}
		return
	}

	g := &ghClient{token: os.Getenv("GITHUB_TOKEN"), http: &http.Client{Timeout: 45 * time.Second}}
	if g.token == "" {
		log.Printf("warning: GITHUB_TOKEN not set; GitHub allows only 60 requests/hour without it")
	}

	type cand struct {
		r    repoInfo
		seed bool
	}
	var cands []cand
	var now []Project
	if err := readData(*out, &now); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}
	seen := map[string]bool{}
	byRepo := map[string]*Project{}
	for i := range now {
		byRepo[strings.ToLower(now[i].Repo)] = &now[i]
	}
	for _, s := range seeds {
		seen[strings.ToLower(s)] = true
		cands = append(cands, cand{repoInfo{FullName: s}, true})
	}
	for _, p := range now { // before the searches, so that a renamed project is met under its listed entry first
		if key := strings.ToLower(p.Repo); !seen[key] {
			seen[key] = true
			cands = append(cands, cand{repoInfo{FullName: p.Repo}, true})
		}
	}
	if !*seedOnly {
		listed, err := g.decompFunRepos()
		if err != nil && !*allowPartial {
			log.Fatalf("could not read the decomp.fun project directory: %v", err)
		}
		if err != nil {
			log.Printf("warning: could not read the decomp.fun project directory: %v", err)
		}
		for _, r := range listed {
			key := strings.ToLower(r.FullName)
			if seen[key] {
				continue
			}
			seen[key] = true
			cands = append(cands, cand{r, false})
		}
		crosscheck, err := g.unbakedRepos()
		if err != nil && !*allowPartial {
			log.Fatalf("could not read the unbaked.games project directory: %v", err)
		}
		if err != nil {
			log.Printf("warning: could not read the unbaked.games project directory: %v", err)
		}
		for _, r := range crosscheck {
			key := strings.ToLower(r.FullName)
			if seen[key] {
				continue
			}
			seen[key] = true
			cands = append(cands, cand{r, false})
		}
		since := time.Now().AddDate(0, -*months, 0).Format("2006-01-02")
		for _, r := range g.search(*minStars, since) {
			if seen[strings.ToLower(r.FullName)] {
				continue
			}
			seen[strings.ToLower(r.FullName)] = true
			name := r.FullName[strings.Index(r.FullName, "/")+1:]
			meta := name + " " + r.Description + " " + strings.Join(r.Topics, " ")
			if notDecompName.MatchString(name+" "+strings.Join(r.Topics, " ")) || notDecompDesc.MatchString(r.Description) || !decompWord.MatchString(meta) {
				continue // cheap filter before reading any files: ports, recomps, tools, lists
			}
			cands = append(cands, cand{r, false})
		}
	}
	log.Printf("checking %d candidate repos", len(cands))

	results := make([]scanResult, len(cands))
	listed := make([]*Project, len(cands))
	for i, c := range cands {
		listed[i] = byRepo[strings.ToLower(c.r.FullName)]
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, c := range cands {
		wg.Add(1)
		go func(i int, c cand) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = g.scan(c.r, c.seed)
		}(i, c)
	}
	wg.Wait()

	var failed []string
	for i, r := range results {
		if r.Failed && listed[i] != nil {
			log.Printf("KEPT %s as it was: %s", r.Repo, clip(r.Reason, 300))
		} else if r.Failed {
			failed = append(failed, r.Repo+": "+r.Reason)
		}
	}
	if len(failed) > 0 && !*allowPartial {
		for _, f := range failed {
			log.Printf("FAILED %s", clip(f, 300))
		}
		log.Fatalf("%d repos could not be read (rate limit or GitHub errors); not writing %s. Re-run later, or pass -allow-partial.", len(failed), *out)
	}
	var refused []string
	for _, r := range results {
		if strings.HasPrefix(r.Reason, "refuses AI") {
			refused = append(refused, r.Repo+" — "+r.Reason)
		} else if r.P == nil && *verbose {
			log.Printf("skip %s: %s", r.Repo, r.Reason)
		}
	}
	ps, removed := weekly(results, listed)
	for _, r := range removed {
		log.Printf("REMOVED %s", clip(r, 400))
	}
	pins, err := pinnedOverlay(ps, *out, filepath.Join(filepath.Dir(*out), "pins.json"))
	if err != nil {
		log.Fatal(err)
	}
	ps, err = submittedOverlay(ps, filepath.Join(filepath.Dir(*out), "submissions.json"), pins)
	if err != nil {
		log.Fatal(err)
	}
	for _, r := range refused {
		log.Printf("EXCLUDED %s", clip(r, 400))
	}
	b, _ := json.MarshalIndent(ps, "", "  ")
	b = append(b, '\n')
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil && filepath.Dir(*out) != "." {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %d projects to %s (%d GitHub/HTTP calls)", len(ps), *out, g.calls)
	for _, p := range ps {
		log.Printf("  %-22s %-9s %-8s supported=%-5v %5.1f%%  %s", p.ID, p.Console, p.AIPolicy, p.Supported, p.ProgressPct, p.Repo)
	}
}
