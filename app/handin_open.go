package main

// What is already waiting for a project's team: its open pull requests, which of them are DecompQuest's,
// and which source files they cover. Used before a piece starts and again before work is sent.

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/ghpr"
)

const (
	handInBranch = "decompquest/"                   // every pull request branch starts with this
	handInMarker = "<!-- decompquest-handin:v1 -->" // and every description ends with this
	openWorkAge  = 10 * time.Minute                 // how old the picture may be when choosing a piece
)

var (
	githubAPIBase = "https://api.github.com"
	ghCacheMu     sync.Mutex
	ghCache       *ghpr.Cache

	openMu   sync.Mutex // one reader at a time, so parallel workers share one answer
	openData sync.Mutex // guards the two maps; never held while waiting for GitHub
	openSeen = map[string]openWork{}
	openFail = map[string]time.Time{} // do not ask again before this
)

type openPull struct {
	ghpr.Pull
	Files []string
}

type openWork struct {
	At     time.Time
	Pulls  []openPull
	Issues []ghpr.Issue
}

func githubClient() *ghpr.Client {
	ghCacheMu.Lock()
	defer ghCacheMu.Unlock()
	if p := filepath.Join(dataDir, "github-cache.json"); ghCache == nil || ghCache.Path != p {
		ghCache = &ghpr.Cache{Path: p}
	}
	return &ghpr.Client{Token: getConfig().GitHubToken, API: githubAPIBase, Cache: ghCache}
}

func isDecompQuestPull(p ghpr.Pull) bool {
	return strings.HasPrefix(p.Head.Ref, handInBranch) || strings.HasPrefix(p.Head.Ref, "sparecycles/") || strings.Contains(p.Body, handInMarker)
}

func lastOpenWork(p Project) (openWork, time.Time) {
	openData.Lock()
	defer openData.Unlock()
	return openSeen[strings.ToLower(p.Repo)], openFail[strings.ToLower(p.Repo)]
}

// readOpenWork returns the project's open pull requests, at most maxAge old. An error means the
// picture is not complete; a list that was read earlier is still returned with it.
func readOpenWork(p Project, maxAge time.Duration) (openWork, error) {
	openMu.Lock()
	defer openMu.Unlock()
	key := strings.ToLower(p.Repo)
	old, until := lastOpenWork(p)
	if !old.At.IsZero() && time.Since(old.At) < maxAge {
		return old, nil
	}
	if time.Now().Before(until) {
		return old, &ghpr.RateLimitError{Until: until}
	}
	gh := githubClient()
	fail := func(err error) (openWork, error) {
		var limit *ghpr.RateLimitError
		if errors.As(err, &limit) {
			openData.Lock()
			openFail[key] = limit.Until
			openData.Unlock()
		}
		return old, err
	}
	pulls, err := gh.OpenPulls(p.Repo)
	if err != nil {
		return fail(err)
	}
	issues, err := gh.OpenIssues(p.Repo)
	if err != nil {
		return fail(err)
	}
	now := openWork{At: time.Now(), Issues: issues}
	for _, pull := range pulls {
		files, err := gh.PullFiles(p.Repo, pull)
		if err != nil {
			if old.At.IsZero() { // part of the list is better than nothing when choosing a piece
				old = openWork{Pulls: now.Pulls, Issues: now.Issues}
				openData.Lock()
				openSeen[key] = old
				openData.Unlock()
			}
			return fail(err)
		}
		now.Pulls = append(now.Pulls, openPull{pull, files})
	}
	openData.Lock()
	openSeen[key] = now
	openData.Unlock()
	return now, nil
}

// claimsFile: only source files say "I am working on this". Every pull request touches shared lists
// such as configure.py or decompdecomp.json, and those must not block everybody else.
func claimsFile(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".c", ".cc", ".cp", ".cpp", ".cxx":
		return !strings.HasPrefix(rel, "best/") // decompdecomp's unfinished attempts
	}
	return false
}

// claims maps each source file to the pull request that covers it, leaving out the user's own.
func (w openWork) claims(own map[string]bool) map[string]string {
	out := map[string]string{}
	for _, p := range w.Pulls {
		if own[p.URL] {
			continue
		}
		for _, f := range p.Files {
			if claimsFile(f) {
				out[f] = p.URL
			}
		}
	}
	return out
}

// issueNames lists the file names other people's open issues mention: "claim: game/act_ganon.cpp" is how
// several teams divide the work. Only the last part of a path counts, because teams write paths
// differently; leaving one file too many alone is better than doing somebody's work twice.
func (w openWork) issueNames(me string) map[string]bool {
	out := map[string]bool{}
	for _, i := range w.Issues {
		if me != "" && strings.EqualFold(i.User.Login, me) {
			continue
		}
		claim := strings.HasPrefix(strings.ToLower(strings.TrimSpace(i.Title)), "claim")
		for _, word := range strings.FieldsFunc(i.Title, func(r rune) bool { return strings.ContainsRune(" :,;`'\"()[]", r) }) {
			if !claim && !strings.Contains(word, ".c") && !strings.Contains(word, "/") {
				continue
			}
			base := path.Base(strings.TrimRight(word, "./"))
			stem := base
			if claimsFile(base) {
				stem = strings.TrimSuffix(base, path.Ext(base))
			}
			for _, name := range []string{base, stem + ".c", stem + ".cp", stem + ".cc", stem + ".cpp"} {
				out[name] = true
			}
		}
	}
	return out
}

// covered returns a check that says why a source file is taken by somebody else, or "".
func (w openWork) covered(me string) func(rel string) string {
	pulls, issues := w.claims(nil), w.issueNames(me)
	return func(rel string) string {
		switch {
		case pulls[rel] != "":
			return "Waiting: somebody else's open pull request covers the same file."
		case claimsFile(rel) && issues[path.Base(rel)]:
			return "Waiting: somebody has claimed the same file in an open issue."
		}
		return ""
	}
}

func (w openWork) decompQuest() []openPull {
	var out []openPull
	for _, p := range w.Pulls {
		if isDecompQuestPull(p.Pull) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// mustStepBack is the rule for two computers sending at the same moment. Both see the same list, and
// GitHub numbers pull requests in order, so the lower number always stays and the higher one closes.
func (w openWork) mustStepBack(number, maxOpen int) (string, bool) {
	var mine *openPull
	before := 0
	for i := range w.Pulls {
		if w.Pulls[i].Number == number {
			mine = &w.Pulls[i]
		}
	}
	if mine == nil {
		return "", false
	}
	for _, p := range w.decompQuest() {
		if p.Number >= number {
			continue
		}
		before++
		if strings.EqualFold(p.User.Login, mine.User.Login) {
			return "Another of your computers sent work for this game first.", true
		}
	}
	if before >= maxOpen {
		return "Another DecompQuest user's work arrived first and filled the last open place.", true
	}
	files := map[string]bool{}
	for _, f := range mine.Files {
		if claimsFile(f) {
			files[f] = true
		}
	}
	for _, p := range w.Pulls {
		if p.Number >= number {
			continue
		}
		for _, f := range p.Files {
			if files[f] {
				return "Somebody else sent the same file first.", true
			}
		}
	}
	return "", false
}

// ownPulls: the pull requests this computer opened.
func ownPulls(id string) map[string]bool {
	out := map[string]bool{}
	stMu.Lock()
	defer stMu.Unlock()
	for _, pc := range st.Pieces {
		if pc.Project == id && pc.Status == "sent" && pc.PRURL != "" {
			out[pc.PRURL] = true
		}
	}
	return out
}

// workToAvoid is the picture used for choosing the next piece. If GitHub cannot be read now, the last
// one is used; sending checks again and waits instead.
func workToAvoid(p Project) openWork {
	w, err := readOpenWork(p, openWorkAge)
	if err != nil {
		logf("%s: open pull requests and issues could not be read: %v", p.ID, err)
	}
	return w
}

// claimedSources: files somebody else has an open pull request or issue about. Pull requests give full
// paths, issues only file names.
func claimedSources(p Project) map[string]bool {
	w := workToAvoid(p)
	out := w.issueNames(getConfig().GitHubUser)
	for rel := range w.claims(ownPulls(p.ID)) {
		out[rel] = true
	}
	return out
}

func checkProblem(err error) *waitError {
	var limit *ghpr.RateLimitError
	if errors.As(err, &limit) {
		return &waitError{Code: "check", Text: "Waiting: GitHub asked us to slow down. Trying again after " + formatClock(limit.Until) + ".", Retry: time.Until(limit.Until)}
	}
	if ghpr.StatusCode(err) == 401 {
		return &waitError{Code: "signin", Text: "Waiting: your GitHub sign-in has expired. Sign in again to send this work.", Retry: time.Minute}
	}
	return &waitError{Code: "check", Text: "Waiting: the project's open pull requests and claims could not be checked. Nothing is sent until they can.", Retry: 5 * time.Minute}
}

// spread adds a random wait, so many computers waiting for the same place do not all try at once.
func spread(d time.Duration) time.Duration { return d + rand.N(2*d) }

func formatClock(t time.Time) string {
	if getConfig().TimeFormat == "12h" {
		return t.Local().Format("3:04 PM")
	}
	return t.Local().Format("15:04")
}

// waitError says why finished work stays on this computer for now.
type waitError struct {
	Code  string // disabled, consent, paused, ask, kept, signin, check, yours, full, claimed, held, recheck, gather, refused, rules
	Text  string
	URL   string
	Retry time.Duration
}

func (e *waitError) Error() string { return e.Text }

func fullText(open, max int) string {
	if max == 0 {
		return "Waiting: this team is not taking DecompQuest pull requests right now."
	}
	if max == 1 {
		return "Waiting: 1 of 1 DecompQuest pull request is open for this game."
	}
	return fmt.Sprintf("Waiting: %d of %d DecompQuest pull requests are open for this game.", open, max)
}
