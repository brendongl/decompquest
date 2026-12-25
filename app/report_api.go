package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/report"
)

// Problem reports. The app fills in a draft, the user sees and edits it, and only POST /api/report/send talks to
// the service. What it sends is one report.Report, field for field what the form shows.

// registerReportRoutes adds the endpoints for problem reports and the opt-in counter.
func registerReportRoutes(get getRoute, post postRoute) {
	get("/api/report", func(w http.ResponseWriter, r *http.Request) {
		if !canControl(r) {
			httpErr(w, 403, "Only the owner of this DecompQuest can see its reports.")
			return
		}
		writeJSON(w, map[string]any{"service": serviceBase() != "", "sent": sentReports()})
	})
	post("/api/report/draft", false, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in)
		writeJSON(w, map[string]any{"report": draftReport(in.Error), "service": serviceBase() != ""})
	})
	// check runs on this computer only: it cleans the text and prepares the copy and GitHub versions.
	post("/api/report/check", false, func(w http.ResponseWriter, r *http.Request) {
		if in, ok := readReport(w, r); ok {
			clean := in.Clean(reportContext())
			writeJSON(w, map[string]any{"report": clean, "changed": clean != in, "text": clean.Text(), "github": githubReportLink(clean)})
		}
	})
	post("/api/report/send", false, func(w http.ResponseWriter, r *http.Request) {
		in, ok := readReport(w, r)
		if !ok {
			return
		}
		clean := in.Clean(reportContext())
		if clean != in { // never send something other than what is on the screen
			writeJSON(w, map[string]any{"report": clean, "changed": true})
			return
		}
		if clean.Empty() {
			httpErr(w, 400, "Say in a few words what happened, then press Send.")
			return
		}
		link, problem := sendReport(clean)
		if problem != "" {
			httpErr(w, 502, problem)
			return
		}
		writeJSON(w, map[string]any{"link": link})
	})
}

func readReport(w http.ResponseWriter, r *http.Request) (report.Report, bool) {
	var in report.Report
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil {
		httpErr(w, 400, "DecompQuest could not read this report. Nothing was sent. Close the form, open it again and retry.")
		return in, false
	}
	in.What, in.Error, in.Log = strings.TrimSpace(in.What), strings.TrimSpace(in.Error), strings.TrimSpace(in.Log)
	return in, true
}

func sendReport(r report.Report) (link, problem string) {
	const fallback = " Your text is still here: you can copy the report or post it on GitHub instead."
	code, b, connected, err := callService(http.MethodPost, "/v1/reports", r)
	var out struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	if err == nil {
		_ = json.Unmarshal(b, &out)
	}
	switch {
	case !connected:
		return "", "The report service could not be reached, so nothing was sent." + fallback
	case out.Error == "" && (err != nil || code >= 500 || code == http.StatusCreated && !reportIDRe.MatchString(out.ID)):
		// It may have been saved before the answer got lost. The service recognises the same report from the same
		// sender for the rest of the day.
		return "", "The answer got lost, so it is not known whether your report arrived. You can press Try again: the same report is not counted twice."
	case code == http.StatusTooManyRequests:
		return "", "You have sent several reports already, so this one was not taken. Try again later today." + fallback
	case code != http.StatusCreated:
		return "", "The report service did not take the report." + fallback
	}
	link = serviceBase() + "/r/" + out.ID
	rememberReport(link)
	return link, ""
}

var reportIDRe = regexp.MustCompile(`^[a-z0-9]{8,64}$`)

// githubReportLink opens the repository's own bug form with the report filled in.
func githubReportLink(r report.Report) string {
	details := r
	details.What, details.Version = "", ""
	q := url.Values{"template": {"bug.yml"}, "version": {r.Version}, "happened": {r.What}, "evidence": {strings.TrimSpace(details.Text())}}
	link := projectHome + "/issues/new?" + q.Encode()
	if len(link) > 7000 { // browsers and GitHub cut very long addresses
		details.Log = ""
		q.Set("evidence", strings.TrimSpace(details.Text()))
		link = projectHome + "/issues/new?" + q.Encode()
	}
	if len(link) > 7000 {
		q.Del("evidence")
		link = projectHome + "/issues/new?" + q.Encode()
	}
	return link
}

// ---------- the reports this install sent ----------

type sentReport struct {
	Link string    `json:"link"`
	Sent time.Time `json:"sent"`
}

var sentMu sync.Mutex

func sentReportsPath() string { return filepath.Join(dataDir, "reports.json") }

func sentReports() []sentReport {
	sentMu.Lock()
	defer sentMu.Unlock()
	return readSentReports()
}

func readSentReports() []sentReport {
	list := []sentReport{}
	if b, err := os.ReadFile(sentReportsPath()); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	return list
}

func rememberReport(link string) {
	sentMu.Lock()
	defer sentMu.Unlock()
	list := append([]sentReport{{link, time.Now().UTC()}}, readSentReports()...)
	b, _ := json.Marshal(list[:min(len(list), 20)])
	if err := os.WriteFile(sentReportsPath(), b, 0o600); err != nil {
		logf("could not save the report link: %v", err)
	}
}

// ---------- what a draft contains ----------

func draftReport(shown string) report.Report {
	log, lastError := recentLog()
	stMu.Lock()
	stuck := live.Mode == "waiting" && strings.HasPrefix(live.Reason, "DecompQuest could not finish this piece")
	stMu.Unlock()
	// Reports with the same error are joined, so an old error must not be attached to an unrelated complaint. It is
	// still visible in the log part.
	if shown = strings.TrimSpace(shown); shown == "" && stuck {
		shown = lastError
	}
	return report.Report{
		Version: version,
		System:  report.System(runtime.GOOS, runtime.GOARCH, os.Getenv("SPARECYCLES_CONTAINER") == "1"),
		Project: currentProject(),
		Error:   shortHandIn(dropAIText(shown)),
		Log:     log,
	}.Clean(reportContext())
}

func currentProject() string {
	stMu.Lock()
	id := live.Project
	stMu.Unlock()
	if id == "" {
		for _, p := range getConfig().Projects {
			if p.Enabled {
				id = p.ID
				break
			}
		}
	}
	if _, listed := projectByID(id); !listed {
		return ""
	}
	return id
}

// reportContext is what the scrubber needs to know: this computer's private values, and which GitHub repositories
// belong to a project and may therefore be named.
func reportContext() report.Known {
	k := report.Known{Private: privateStrings(), Repos: []string{strings.TrimPrefix(projectHome, "https://github.com/")}}
	for _, p := range allProjects() {
		k.Repos = append(k.Repos, p.Repo)
	}
	return k
}

// privateStrings are the exact values on this computer that must never appear in a report.
func privateStrings() []string {
	c := getConfig()
	home, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	out := []string{home, filepath.Base(home), host, dataDir, c.WorkDir, c.APIKey, c.APIBase, c.GitHubToken, c.GitHubUser,
		c.Nickname, c.InstallID, c.LinkCode, c.LinkSecret, c.RelayURL, os.Getenv("USER"), os.Getenv("USERNAME"), os.Getenv("LOGNAME")}
	if b, err := os.ReadFile(filepath.Join(dataDir, "counter-id")); err == nil {
		out = append(out, string(b))
	}
	for _, p := range c.Projects {
		if p.GameFile != "" {
			name := filepath.Base(p.GameFile)
			out = append(out, p.GameFile, name, strings.TrimSuffix(name, filepath.Ext(name)))
		}
	}
	return out
}

var (
	logLineRe   = regexp.MustCompile(`^\d{4}/\d\d/\d\d (\d\d:\d\d:\d\d) (.*)$`)
	exceptionRe = regexp.MustCompile(`^[\w.]*(?:Error|Exception|Interrupt|Exit)\b.*`)
	aiTextRe    = regexp.MustCompile(`(?s)(the AI session failed\. Check sign-in and model access in Settings).*`)
	startedRe   = regexp.MustCompile(`^DecompQuest \S+ on `)
	// The log messages a report may quote. Anything else in the log is left out, because it was never checked for
	// private content. The live activity shown on the dashboard is AI chat and is never used.
	reportable = []string{"shift started", "shift stopped: ", "install ", "work error: ", "hand-in ", "update recovery: ",
		"listen: ", "could not cap "}
	handInRe     = regexp.MustCompile(`(?s)hand-in (?:queue )?([a-z0-9][a-z0-9._-]*): .*`)
	httpStatusRe = regexp.MustCompile(`: ([1-5][0-9][0-9])\b`)
)

// shortHandIn keeps only the project and GitHub's status code: hand-in errors are full of account names.
func shortHandIn(s string) string {
	return handInRe.ReplaceAllStringFunc(s, func(m string) string {
		what := "did not finish"
		if code := httpStatusRe.FindStringSubmatch(m); code != nil {
			what = "GitHub answered " + code[1]
		}
		return "hand-in " + handInRe.FindStringSubmatch(m)[1] + ": " + what
	})
}

// dropAIText cuts the AI's own words, which one message quotes at its end.
func dropAIText(s string) string { return aiTextRe.ReplaceAllString(s, "$1.") }

// recentLog returns the last recognised log messages and, if there is one, the newest work error.
func recentLog() (text, lastError string) {
	f, err := os.Open(filepath.Join(dataDir, "sparecycles.log"))
	if err != nil {
		return "", ""
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > 64<<10 {
		_, _ = f.Seek(-64<<10, io.SeekEnd)
	}
	type entry struct{ at, first, cause string }
	var all []entry
	keep, quotesAI := false, false
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 256<<10)
	for sc.Scan() {
		m := logLineRe.FindStringSubmatch(sc.Text())
		if m == nil { // the rest of a longer message: only the line that names the cause is useful
			if line := strings.TrimSpace(sc.Text()); keep && !quotesAI && strings.HasPrefix(all[len(all)-1].first, "work error: ") && exceptionRe.MatchString(line) {
				all[len(all)-1].cause = line
			}
			continue
		}
		msg := dropAIText(m[2])
		quotesAI = msg != m[2]
		if startedRe.MatchString(msg) {
			msg = "app started"
			keep = true
		} else {
			keep = false
			for _, prefix := range reportable {
				keep = keep || strings.HasPrefix(msg, prefix)
			}
		}
		if keep {
			all = append(all, entry{at: m[1], first: tailCut(shortHandIn(msg), 300)})
		}
	}
	var lines []string
	for _, e := range all[max(0, len(all)-12):] {
		line := e.first
		if e.cause != "" {
			line += " | " + tailCut(e.cause, 200)
		}
		if strings.HasPrefix(e.first, "work error: ") {
			lastError = strings.TrimPrefix(line, "work error: ")
		}
		lines = append(lines, e.at+" "+line)
	}
	text = strings.Join(lines, "\n")
	for len(text) > report.MaxLog && strings.Contains(text, "\n") { // drop the oldest lines first
		text = text[strings.IndexByte(text, '\n')+1:]
	}
	return text, lastError
}

func tailCut(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}
