// Command scanner builds registry/projects.json: the public list of decompilation projects Spare Cycles
// may offer. A project is listed only if its own docs welcome AI contributions, or the repo is clearly
// AI-assisted (agent briefs such as AGENTS.md / CLAUDE.md). Any repo whose docs refuse AI/LLM work is
// dropped. Only decomp-toolkit (dtk) template projects are marked supported in
// the public feed: older clients must not execute newer adapter recipes.
//
//	GITHUB_TOKEN=$(gh auth token) go run ./scanner -out registry/projects.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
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

type repoInfo struct {
	FullName      string   `json:"full_name"`
	DefaultBranch string   `json:"default_branch"`
	Description   string   `json:"description"`
	Topics        []string `json:"topics"`
	Fork          bool     `json:"fork"`
	Archived      bool     `json:"archived"`
	Stars         int      `json:"stargazers_count"`
	PushedAt      string   `json:"pushed_at"`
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

// ---------- AI policy ----------

var (
	aiTerm = regexp.MustCompile(`(?i)(\bAI\b|\bA\.I\.|\bLLMs?\b|large language models?|\blanguage models?\b|chat ?gpt|\bcopilot\b|\bclaude\b|\bgemini\b|\bcodex\b|\bcursor\b|generative|machine[- ]generated|\bai[- ](generated|assisted|written|tools?|agents?)\b|\bagents?\b|\bvibe[- ]?cod)`)
	// a sentence that refuses AI work
	aiNeg          = regexp.MustCompile(`(?i)(\bnot\s+(be\s+)?(accept|allow|permit|welcome|tolerat|consider|merg)\w*|\b(won't|will not|do not|don't|does not|cannot|can't|shall not|must not)\s+(be\s+)?(accept|allow|merge|take|review|use|submit|contribut)\w*|\bprohibit\w*|\bban(ned|s)?\b|\bforbid\w*|\bdisallow\w*|not permitted|\breject\w*|\bclosed?\s+(without|immediately)|\bno\s+(ai|llm|chatgpt|copilot|machine)\b|\brefus\w*|\b(never|please don't|please do not)\s+(use|submit|send|contribut)\w*|zero[- ]tolerance|\bnot (okay|ok|fine|welcome)\b)`)
	aiYes          = regexp.MustCompile(`(?i)\b(welcome[sd]?|allowed|accepted|encouraged|permitted|fine to|ok to|okay to|happy to (accept|take|review)|feel free to use|ai[- ]first)\b`)
	aiUsed         = regexp.MustCompile(`(?i)(\b(ai|llms?|claude|chat ?gpt|codex|copilot)\b.{0,100}\b(used|leveraged|helped|generated|wrote|written|created|built|assisted)\b|\b(written|created|built|made|generated)\b.{0,100}\b(with|using|by)\b.{0,40}\b(ai|llms?|claude|chat ?gpt|codex|copilot)\b|\bmulti-agent workflow\b)`)
	notAProjectBan = regexp.MustCompile(`(?i)(projects? that forbid it|repositories? that (forbid|ban|disallow)|no ai co-?author trailers?|no ai output is trusted on its own|no ai (is|was) involved in (merging|the merge))`)
	// terms that name AI unambiguously (bare "agent"/"cursor"/"codex" alone is not enough for a welcome)
	aiStrong = regexp.MustCompile(`(?i)(\bAI\b|\bLLMs?\b|language models?|chat ?gpt|\bcopilot\b|\bclaude\b|machine[- ]generated|\bai[- ]\w+)`)
	// "AI" that means the game's own AI (enemy AI, AI-controlled Kirby), or app features that need no AI key
	gameAI           = regexp.MustCompile(`(?i)\b(enemy|enemies|cpu|npc|opponent|computer|boss|actor|game|racer|kart|ally|partner)\s+AI\b|\bAI[- ](controlled|players?|opponents?|routines?|logic|behaviou?rs?|states?|scripts?|drivers?|racers?|characters?|partners?|kirby|code paths?|difficulty|tables?|key|api key)\b|\bno AI (key|api key|needed)\b|\bneeds no AI\b`)
	sentEnd          = regexp.MustCompile(`[.!?]+(\s+|$)`)
	listItem         = regexp.MustCompile(`^\s*([-*+]|\d+[.)])\s+`)
	githubPolicyLink = regexp.MustCompile(`\[[^\]]*\]\(https://github\.com/[^)\s]+\)`)
)

var preferredVersions = map[string]string{
	// This fork's configure.py retains upstream's Japanese default, but its own
	// README names the North American build as the main target.
	"chasem-dev/sms-english": "GMSE01",
}

func sentences(text string) []string {
	var out []string
	for _, para := range regexp.MustCompile(`\n\s*\n`).Split(text, -1) {
		var chunks []string
		cur := ""
		for _, ln := range strings.Split(para, "\n") {
			if listItem.MatchString(ln) || strings.HasPrefix(strings.TrimSpace(ln), "#") || strings.HasPrefix(strings.TrimSpace(ln), "|") {
				if strings.TrimSpace(cur) != "" {
					chunks = append(chunks, cur)
				}
				cur = ln
				continue
			}
			cur += " " + ln
		}
		if strings.TrimSpace(cur) != "" {
			chunks = append(chunks, cur)
		}
		for _, c := range chunks {
			for _, s := range sentEnd.Split(c, -1) {
				s = strings.Join(strings.Fields(s), " ")
				if s != "" {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimSpace(s[:n]) + "…"
}

type policy struct {
	Kind     string // welcomes | assisted | banned | none
	Evidence string
	Bans     []string // every refusing sentence (for the log)
}

const norrathAIEvidence = "README.md: \"AI agents have worked on the decompilation; C attempts are kept as matches only when they pass decompdecomp's byte-for-byte comparison.\""

const gexForkAIEvidence = "The fork author's commit f551c66706fab742625ec1049588e211544d82d9 explicitly identifies their own reconstruction as made using Claude and Ghidra: https://github.com/Teraunce/Gex64Decomp/commit/f551c66706fab742625ec1049588e211544d82d9"

func classify(repo string, docs map[string]string, agentFiles []string) policy {
	var p policy
	var welcome string
	var assisted string
	names := make([]string, 0, len(docs))
	for n := range docs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, s := range sentences(docs[n]) {
			s = gameAI.ReplaceAllString(mdEmph.ReplaceAllString(s, ""), "")
			if !aiTerm.MatchString(s) {
				continue
			}
			if aiNeg.MatchString(s) {
				if aiStrong.MatchString(s) && !notAProjectBan.MatchString(s) && !overridden(repo, s) {
					p.Bans = append(p.Bans, fmt.Sprintf("%s: %q", n, clip(s, 240)))
				}
				continue
			}
			// A label such as "Other author's AI-assisted fork" is evidence
			// about that other repository, not this project's contribution
			// policy. Keep bans above conservative; only positive evidence is
			// stripped of foreign GitHub link labels.
			claim := githubPolicyLink.ReplaceAllStringFunc(s, func(link string) string {
				i := strings.LastIndex(link, "](https://")
				if i < 0 {
					return link
				}
				u, err := url.Parse(link[i+2 : len(link)-1])
				if err != nil {
					return ""
				}
				parts := strings.Split(strings.Trim(u.Path, "/"), "/")
				if len(parts) >= 2 && strings.EqualFold(parts[0]+"/"+strings.TrimSuffix(parts[1], ".git"), repo) {
					return link
				}
				return ""
			})
			if welcome == "" && aiStrong.MatchString(claim) && aiYes.MatchString(claim) {
				welcome = fmt.Sprintf("%s: %q", n, clip(s, 280))
			}
			if assisted == "" && aiUsed.MatchString(claim) {
				assisted = fmt.Sprintf("%s: %q", n, clip(s, 280))
			}
		}
	}
	switch {
	case len(p.Bans) > 0:
		p.Kind, p.Evidence = "banned", p.Bans[0]
	case welcome != "":
		p.Kind, p.Evidence = "welcomes", welcome
	case strings.EqualFold(repo, "Teraunce/Gex64Decomp"):
		// Primary evidence belongs to this exact fork; its parent merely
		// linking here is not equivalent. A live explicit ban above wins.
		p.Kind, p.Evidence = "assisted", gexForkAIEvidence
	case strings.EqualFold(repo, "ensapra/champions-of-norrath"):
		// Reviewed: the README says AI agents did this work. A live explicit ban above wins.
		p.Kind, p.Evidence = "assisted", norrathAIEvidence
	case len(agentFiles) > 0:
		p.Kind, p.Evidence = "assisted", "Repo includes AI agent briefs: "+strings.Join(agentFiles, ", ")
	case assisted != "":
		p.Kind, p.Evidence = "assisted", assisted
	default:
		p.Kind = "none"
	}
	return p
}

// overrides: sentences flagged as refusals that were checked by hand and are not refusals of AI work.
// key = repo (lowercase), value = substrings of the false-positive sentences.
var notBans = map[string][]string{
	"rodoly/harvestmoonsnesdecomp":    {"If you don't like that it was made with AI's help"},
	"scarface-decomp/scarface_decomp": {"with no AI, the portal compiles"},
	"druthulu/bfm-decomp":             {"no AI trailers"},
	"n0zom1z0/th08":                   {"mermaid flowchart"},
	"mudcrab-team/skyrim_decomp":      {"states no model or no AI is charted"},
}

func overridden(repo, sentence string) bool {
	for _, sub := range notBans[strings.ToLower(repo)] {
		if strings.Contains(sentence, sub) {
			return true
		}
	}
	return false
}

// ---------- per-repo scan ----------

type scanResult struct {
	P      *Project
	Repo   string
	Reason string
	Failed bool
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

var shaRe = regexp.MustCompile(`(?m)^([0-9a-fA-F]{40})\b`)

func (g *ghClient) scan(r repoInfo, isSeed bool) scanResult {
	res := scanResult{Repo: r.FullName}
	if r.DefaultBranch == "" {
		var full repoInfo
		if err := g.api("repos/"+r.FullName, &full); err != nil {
			res.Reason = "not found: " + err.Error()
			res.Failed = len(g.failedFor(r.FullName)) > 0 || !strings.Contains(err.Error(), "HTTP 404")
			return res
		}
		r = full
		res.Repo = r.FullName
	}
	if r.Archived {
		res.Reason = "archived"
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
		res.Reason = "refuses AI: " + strings.Join(pol.Bans, " | ")
		return res
	}
	if pol.Kind == "none" {
		res.Reason = "no AI policy found"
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
			p.SupportNote = "This project uses a different build or checking setup. Spare Cycles cannot safely verify its work yet."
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
	case "scarface-decomp/scarface_decomp":
		p.Console, p.Supported = "Xbox", false
		p.SupportNote = "This project mainly targets PC, with Xbox and PS2 work alongside it. It needs your own compiler and game files, plus a custom local verification adapter that DecompQuest has not tested yet."
	}
}

var (
	versionsRe    = regexp.MustCompile(`(?s)VERSIONS\s*=\s*\[(.*?)\]`)
	quotedRe      = regexp.MustCompile(`"([A-Za-z0-9_]+)"`)
	defIndexRe    = regexp.MustCompile(`DEFAULT_VERSION\s*=\s*VERSIONS\.index\(\s*"([A-Za-z0-9_]+)"\s*\)`)
	defNumRe      = regexp.MustCompile(`DEFAULT_VERSION\s*=\s*(\d+)`)
	yamlObjRe     = regexp.MustCompile(`(?m)^object:\s*"?([^"\s#]+)"?`)
	yamlBaseRe    = regexp.MustCompile(`(?m)^object_base:\s*"?([^"\s#]+)"?`)
	yamlHashRe    = regexp.MustCompile(`(?m)^hash:\s*"?([0-9a-fA-F]{40})"?`)
	revisionRe    = regexp.MustCompile(`(?i)\brev(?:ision)?\s*([0-9]+)\b`)
	serialRe      = regexp.MustCompile(`\b(SLUS|SCUS|SLES|SCES|SLPS|SLPM|SCPS|NUS|CUSA)[-_ ]?(\d{3,5}(?:\.\d{2})?)\b`)
	versionCodeRe = regexp.MustCompile(`^[A-Z0-9]{3}[A-Z][0-9A-Z]{2}`)
)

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
	if len(dirs) == 0 {
		return
	}
	var versions []string
	if m := versionsRe.FindStringSubmatch(conf); m != nil {
		for _, q := range quotedRe.FindAllStringSubmatch(m[1], -1) {
			versions = append(versions, q[1])
		}
	}
	isDir := func(v string) bool {
		for _, d := range dirs {
			if d == v {
				return true
			}
		}
		return false
	}
	ver := ""
	if preferred := preferredVersions[strings.ToLower(repo)]; isDir(preferred) {
		ver = preferred
	} else if m := defIndexRe.FindStringSubmatch(conf); m != nil && isDir(m[1]) {
		ver = m[1]
	} else if m := defNumRe.FindStringSubmatch(conf); m != nil {
		if i, _ := strconv.Atoi(m[1]); i < len(versions) && isDir(versions[i]) {
			ver = versions[i]
		}
	}
	if ver == "" && dd != nil && isDir(dd.DefaultVersion) {
		ver = dd.DefaultVersion
	}
	if ver == "" { // prefer a USA disc code (4th letter E), then the first listed version
		cands := versions
		if len(cands) == 0 {
			cands = dirs
		}
		for _, v := range cands {
			if isDir(v) && len(v) >= 4 && v[3] == 'E' {
				ver = v
				break
			}
		}
		if ver == "" {
			for _, v := range cands {
				if isDir(v) {
					ver = v
					break
				}
			}
		}
	}
	if ver == "" {
		return
	}
	yml := g.file(repo, ref, "config/"+ver+"/config.yml")
	sha := dtkInputSHA(yml, g.file(repo, ref, "config/"+ver+"/build.sha1"))
	revision := dtkRevision(readme, ver, sha)
	obj, base := "", ""
	if m := yamlObjRe.FindStringSubmatch(yml); m != nil {
		obj = m[1]
	}
	if m := yamlBaseRe.FindStringSubmatch(yml); m != nil {
		base = strings.TrimRight(m[1], "/")
	}
	if sha == "" || !isRetailMainDOL(obj) {
		return // not the exact retail GameCube/Wii main.dol the app can extract from a disc
	}
	dol := obj
	if base != "" && !strings.HasPrefix(obj, base+"/") {
		dol = base + "/" + obj
	}
	orig := base
	if orig == "" {
		orig = strings.TrimSuffix(strings.TrimSuffix(dol, "main.dol"), "/")
		orig = strings.TrimSuffix(strings.TrimSuffix(orig, "sys"), "/")
	}
	report := "build/" + ver + "/report.json"
	if strings.Contains(conf, "report_honest.json") {
		report = "build/" + ver + "/report_honest.json"
	}
	p.Template, p.Supported = "dtk", true
	p.Version, p.Revision, p.SHA1, p.DolPath, p.OrigDir, p.Report = ver, revision, sha, dol, orig, report
	if g.file(repo, ref, "tools/gate.py") != "" {
		p.Gate = "python3 tools/gate.py"
	}
}

func isRetailMainDOL(path string) bool {
	return strings.EqualFold(filepath.Base(path), "main.dol")
}

// dtkInputSHA returns the hash of the user's required retail DOL. build.sha1
// describes the project's generated output and may intentionally differ (for
// example when DTK cleans exception tables), so it is only a legacy fallback.
func dtkInputSHA(configYML, buildSHA string) string {
	if m := yamlHashRe.FindStringSubmatch(configYML); m != nil {
		return strings.ToLower(m[1])
	}
	if m := shaRe.FindStringSubmatch(buildSHA); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

func dtkRevision(readme, version, sha string) string {
	for _, line := range strings.Split(readme, "\n") {
		if !strings.Contains(strings.ToUpper(line), strings.ToUpper(version)) ||
			(sha != "" && !strings.Contains(strings.ToLower(line), strings.ToLower(sha))) {
			continue
		}
		if m := revisionRe.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

func platformName(p string) string {
	return map[string]string{"gc": "GameCube", "wii": "Wii", "n64": "N64", "ps": "PS1", "ps1": "PS1", "psx": "PS1",
		"ps2": "PS2", "psp": "PSP", "nds": "DS", "gba": "GBA", "gb": "Game Boy", "gbc": "Game Boy Color",
		"switch": "Switch", "3ds": "3DS", "snes": "SNES", "nes": "NES", "saturn": "Saturn", "dc": "Dreamcast",
		"xbox": "Xbox", "xbox360": "Xbox 360", "x360": "Xbox 360", "xenon": "Xbox 360", "pc": "PC", "win32": "PC", "wiiu": "Wii U"}[strings.ToLower(p)]
}

var consoleWords = []struct {
	re   *regexp.Regexp
	name string
}{
	{regexp.MustCompile(`(?i)\bgame ?cube\b|\bngc\b|\bGCN\b`), "GameCube"},
	{regexp.MustCompile(`(?i)\bwii ?u\b`), "Wii U"},
	{regexp.MustCompile(`(?i)\bwii\b`), "Wii"},
	{regexp.MustCompile(`(?i)\bn64\b|nintendo 64`), "N64"},
	{regexp.MustCompile(`(?i)\bps2\b|playstation[ -]?2\b`), "PS2"},
	{regexp.MustCompile(`(?i)\bpsx\b|\bps1\b|playstation[ -]?(1|one)\b|\bplaystation($|[^-\s0-9])|playstation\s+[^0-9\s]`), "PS1"},
	{regexp.MustCompile(`(?i)\bpsp\b`), "PSP"},
	{regexp.MustCompile(`(?i)\bnds\b|nintendo ds\b|\bDS\b`), "DS"},
	{regexp.MustCompile(`(?i)\bgba\b|game ?boy advance`), "GBA"},
	{regexp.MustCompile(`(?i)nintendo switch`), "Switch"},
	{regexp.MustCompile(`(?i)\bsnes\b|super nintendo`), "SNES"},
	{regexp.MustCompile(`(?i)\bdreamcast\b`), "Dreamcast"},
	{regexp.MustCompile(`(?i)\bsaturn\b`), "Saturn"},
	{regexp.MustCompile(`(?i)\bxbox[ -]?360\b|\bx360\b`), "Xbox 360"},
	{regexp.MustCompile(`(?i)\bxbox\b`), "Xbox"},
}

func guessConsole(r repoInfo, readme, ver string) string {
	if versionCodeRe.MatchString(ver) {
		switch ver[0] {
		case 'G', 'D':
			return "GameCube"
		case 'R', 'S':
			return "Wii"
		}
	}
	if strings.HasPrefix(ver, "SLUS") || strings.HasPrefix(ver, "SLES") || strings.HasPrefix(ver, "SCUS") {
		// ambiguous between PS1/PS2: fall through to text
	}
	for _, t := range r.Topics {
		switch t {
		case "nintendo-switch", "switch":
			return "Switch"
		}
	}
	head := readme
	if len(head) > 3000 {
		head = head[:3000]
	}
	// the console named first wins (description and topics before the README)
	for _, text := range []string{r.Description + " " + strings.Join(r.Topics, " "), head} {
		best, at := "", len(text)+1
		for _, c := range consoleWords {
			if loc := c.re.FindStringIndex(text); loc != nil && loc[0] < at {
				best, at = c.name, loc[0]
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}

var (
	descGameRe = regexp.MustCompile(`(?i)(?:decompilation|decomp|disassembly|reverse[- ]engineering)\s+(?:project\s+)?(?:of|for)\s+(?:the\s+game\s+)?(?:[_*]+)?(.+?)(?:[_*]+)?\s*(?:\(|\bfor the\b|\bfor\b|\bon\b|\bin\b|[.,;]|$)`)
	descLeadRe = regexp.MustCompile(`^(.+?)\s+(?:matching\s+)?(?:decompilation|decomp)\b`)
	mdEmph     = regexp.MustCompile("[*`]")
	mdNoise    = regexp.MustCompile(`[*_` + "`" + `]`)
)

// knownNames: repositories whose own text does not name the game plainly. Checked by hand (disc ID or repository page).
var knownNames = map[string]string{
	"freeqaz/rb3":                     "Rock Band 3",
	"grien25/sdwiidecomp":             "Spider-Man: Shattered Dimensions",
	"nautaro/dbz-bt4-tag-team-decomp": "Dragon Ball Z: Budokai Tenkaichi 4",
}

func gameName(r repoInfo, readme string) string {
	if n := knownNames[strings.ToLower(r.FullName)]; n != "" {
		return n
	}
	for _, s := range []string{r.Description, firstProse(readme)} {
		if m := descGameRe.FindStringSubmatch(s); m != nil {
			if n := tidyName(m[1]); len(n) > 2 && len(n) < 80 {
				return n
			}
		}
		if m := descLeadRe.FindStringSubmatch(s); m != nil {
			n := tidyName(m[1])
			if low := strings.ToLower(n); len(n) > 2 && len(n) < 60 && !strings.HasPrefix(low, "a ") && !strings.HasPrefix(low, "an ") && low != "matching" && !strings.HasPrefix(low, "work") {
				return n
			}
		}
	}
	name := r.FullName[strings.Index(r.FullName, "/")+1:]
	return strings.TrimSuffix(strings.TrimSuffix(name, "-decomp"), "_decomp")
}

var nameTail = regexp.MustCompile(`(?i)\s+(made|built|done|written)\s+(with|using|by)\b.*$|\s+using\s+.*$`)

func tidyName(n string) string {
	n = html.UnescapeString(mdNoise.ReplaceAllString(n, ""))
	if i := strings.Index(n, " - "); i > 2 {
		n = n[:i]
	}
	return strings.TrimSpace(nameTail.ReplaceAllString(n, ""))
}

func firstProse(md string) string {
	for _, ln := range strings.Split(md, "\n") {
		t := strings.TrimSpace(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(ln, ""))
		if len(t) > 30 && !strings.HasPrefix(t, "[") && !strings.HasPrefix(t, "!") && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "|") {
			return t
		}
	}
	return ""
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

func regionFromVersion(v string) string {
	if len(v) >= 4 && versionCodeRe.MatchString(v) {
		switch v[3] {
		case 'E':
			return "USA"
		case 'P':
			return "EUR"
		case 'J':
			return "JPN"
		case 'K':
			return "KOR"
		}
	}
	switch {
	case strings.HasPrefix(v, "SLUS"), strings.HasPrefix(v, "SCUS"), strings.Contains(strings.ToLower(v), "us"):
		return "USA"
	case strings.HasPrefix(v, "SLES"), strings.HasPrefix(v, "SCES"):
		return "EUR"
	case strings.HasPrefix(v, "SLPS"), strings.HasPrefix(v, "SLPM"), strings.HasPrefix(v, "SCPS"):
		return "JPN"
	}
	return ""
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

// ---------- look ----------

var styles = []struct {
	re    *regexp.Regexp
	emoji string
	color string
}{
	{regexp.MustCompile(`(?i)four swords`), "🗡️", "#3fa34d"},
	{regexp.MustCompile(`(?i)wind waker`), "⛵", "#2f8fd8"},
	{regexp.MustCompile(`(?i)twilight princess`), "🐺", "#6b5b95"},
	{regexp.MustCompile(`(?i)skyward`), "🪽", "#4fb3bf"},
	{regexp.MustCompile(`(?i)majora`), "🌙", "#8e44ad"},
	{regexp.MustCompile(`(?i)ocarina`), "🎵", "#2e86c1"},
	{regexp.MustCompile(`(?i)zelda`), "🗡️", "#3fa34d"},
	{regexp.MustCompile(`(?i)melee|smash`), "🥊", "#c0392b"},
	{regexp.MustCompile(`(?i)pikmin`), "🌱", "#e74c3c"},
	{regexp.MustCompile(`(?i)galaxy`), "🌌", "#283593"},
	{regexp.MustCompile(`(?i)sunshine`), "☀️", "#f39c12"},
	{regexp.MustCompile(`(?i)paper mario`), "📜", "#d35400"},
	{regexp.MustCompile(`(?i)kart`), "🏎️", "#e53935"},
	{regexp.MustCompile(`(?i)mario`), "🍄", "#e53935"},
	{regexp.MustCompile(`(?i)metroid`), "🚀", "#ff7043"},
	{regexp.MustCompile(`(?i)kirby`), "🌸", "#f48fb1"},
	{regexp.MustCompile(`(?i)pok[eé]mon`), "⚡", "#fbc02d"},
	{regexp.MustCompile(`(?i)animal crossing`), "🍃", "#66bb6a"},
	{regexp.MustCompile(`(?i)star ?fox`), "🦊", "#ff8f00"},
	{regexp.MustCompile(`(?i)sonic`), "💨", "#1e88e5"},
	{regexp.MustCompile(`(?i)guitar hero|rock ?band`), "🎸", "#d81b60"},
	{regexp.MustCompile(`(?i)donkey kong`), "🍌", "#8d6e63"},
	{regexp.MustCompile(`(?i)luigi`), "👻", "#43a047"},
	{regexp.MustCompile(`(?i)yoshi`), "🦖", "#7cb342"},
	{regexp.MustCompile(`(?i)wario`), "💰", "#fdd835"},
	{regexp.MustCompile(`(?i)fire emblem`), "⚔️", "#3949ab"},
	{regexp.MustCompile(`(?i)crash|spyro`), "🦊", "#ef6c00"},
	{regexp.MustCompile(`(?i)racing|rally|speed`), "🏁", "#546e7a"},
	{regexp.MustCompile(`(?i)soccer|football|tennis|golf|baseball|sports`), "⚽", "#2e7d32"},
}

func styleFor(game, console string) (string, string) {
	for _, s := range styles {
		if s.re.MatchString(game) {
			return s.emoji, s.color
		}
	}
	palette := []string{"#5c6bc0", "#26a69a", "#ab47bc", "#ef5350", "#ffa726", "#42a5f5", "#8d6e63", "#78909c"}
	h := fnv.New32a()
	h.Write([]byte(game))
	return "🎮", palette[h.Sum32()%uint32(len(palette))]
}

// ---------- main ----------

var idBad = regexp.MustCompile(`[^a-z0-9-]+`)

func makeID(repo string, used map[string]bool) string {
	owner, name, _ := strings.Cut(strings.ToLower(repo), "/")
	base := strings.Trim(idBad.ReplaceAllString(name, "-"), "-")
	for _, suf := range []string{"-decomp", "-decompilation"} {
		base = strings.TrimSuffix(base, suf)
	}
	id := base
	if used[id] || id == "" {
		id = strings.Trim(idBad.ReplaceAllString(owner, "-"), "-") + "-" + base
	}
	used[id] = true
	return id
}

func main() {
	out := flag.String("out", "registry/projects.json", "output file")
	seedOnly := flag.Bool("seed-only", false, "only check the built-in seed list (no GitHub search)")
	minStars := flag.Int("min-stars", 0, "minimum stars for GitHub search results")
	months := flag.Int("active-months", 24, "search: only repos pushed within this many months")
	verbose := flag.Bool("v", false, "log why each repo was skipped")
	allowPartial := flag.Bool("allow-partial", false, "write the list even if some repos could not be read")
	flag.Parse()

	g := &ghClient{token: os.Getenv("GITHUB_TOKEN"), http: &http.Client{Timeout: 45 * time.Second}}
	if g.token == "" {
		log.Printf("warning: GITHUB_TOKEN not set; GitHub allows only 60 requests/hour without it")
	}

	type cand struct {
		r    repoInfo
		seed bool
	}
	var cands []cand
	seen := map[string]bool{}
	for _, s := range seeds {
		seen[strings.ToLower(s)] = true
		cands = append(cands, cand{repoInfo{FullName: s}, true})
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
	for _, r := range results {
		if r.Failed {
			failed = append(failed, r.Repo+": "+r.Reason)
		}
	}
	if len(failed) > 0 && !*allowPartial {
		for _, f := range failed {
			log.Printf("FAILED %s", clip(f, 300))
		}
		log.Fatalf("%d repos could not be read (rate limit or GitHub errors); not writing %s. Re-run later, or pass -allow-partial.", len(failed), *out)
	}
	var ps []Project
	used := map[string]bool{}
	usedRepo := map[string]bool{}
	var refused []string
	for _, r := range results {
		if r.P == nil {
			if strings.HasPrefix(r.Reason, "refuses AI") {
				refused = append(refused, r.Repo+" — "+r.Reason)
			} else if *verbose {
				log.Printf("skip %s: %s", r.Repo, r.Reason)
			}
			continue
		}
		key := strings.ToLower(r.P.Repo)
		if usedRepo[key] {
			continue // GitHub redirects renamed repositories to the same canonical repo.
		}
		usedRepo[key] = true
		ps = append(ps, *r.P)
	}
	sort.Slice(ps, func(i, j int) bool {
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
		if ps[i].AIPolicy != ps[j].AIPolicy {
			return ps[i].AIPolicy == "welcomes"
		}
		return strings.ToLower(ps[i].Game) < strings.ToLower(ps[j].Game)
	})
	for i := range ps {
		ps[i].ID = makeID(ps[i].Repo, used)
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
