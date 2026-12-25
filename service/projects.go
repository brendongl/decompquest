package main

// "Add your decomp project": looks at a public repository for the website, remembers which names were submitted and
// says how each one is doing. It decides nothing. The hourly job (scanner/submissions.go) takes only names from here
// and reads every fact again itself.

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/projcheck"
	"github.com/sparecycles/sparecycles/internal/teamfile"
)

const (
	checksPerHour   = 20 // looks by one visitor that are not answered from memory
	looksPerHour    = 60 // by everybody together
	sendsPerDay     = 5
	everyoneSends   = 60
	maxSubmissions  = 2000
	keepLook        = time.Hour
	keepBadLook     = 10 * time.Minute
	keepWaiting     = 30 * 24 * time.Hour // a submission whose file never comes
	projectsEvery   = 10 * time.Minute
	followPerRound  = 200
	answerWithin    = 9 * time.Second // the page asks again if a look takes longer
	maxRememberLook = 500
)

type sentProject struct {
	Repo   string    `json:"repo"`
	RepoID int64     `json:"repoId"`
	Branch string    `json:"branch"`
	Sent   time.Time `json:"sent"`
	Found  time.Time `json:"found,omitempty"` // when we first saw the team's file
}

type look struct {
	done  chan struct{} // closed when the rest is filled in
	at    time.Time
	facts *projcheck.Facts
	view  projcheck.Verdict
	err   error
}

// decision is one line of registry/submissions.json on our main branch.
type decision struct {
	Repo    string   `json:"repo"`
	Was     string   `json:"was"`
	State   string   `json:"state"`
	Reason  string   `json:"reason"`
	Details []string `json:"details"`
	Held    bool     `json:"held"`
}

type board struct {
	site     string // the only website whose pages may ask
	registry string // our own repository, for the published decisions
	gh       *projcheck.GitHub
	sent     *journal[sentProject]

	mu    sync.Mutex
	looks map[string]*look
	busy  chan struct{} // one look at a time: file lists can be long
	decMu sync.RWMutex
	dec   map[string]decision
}

func (b *board) open(dir string) (err error) {
	b.looks, b.busy, b.dec = map[string]*look{}, make(chan struct{}, 1), map[string]decision{}
	b.sent, err = openJournal[sentProject](dir, "projects.jsonl")
	return err
}

func (s *service) projectRoutes(mux *http.ServeMux) {
	page := func(f http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Origin")
			if o := r.Header.Get("Origin"); o != "" && o == s.board.site {
				w.Header().Set("Access-Control-Allow-Origin", o)
			} else if o != "" {
				fail(w, http.StatusForbidden, "Use the page on "+s.board.site+".")
				return
			}
			if s.board.gh == nil {
				fail(w, http.StatusServiceUnavailable, "This server does not take projects.")
				return
			}
			f(w, r)
		}
	}
	mux.HandleFunc("GET /v1/projects", s.handleProjectNames)
	mux.HandleFunc("POST /v1/projects", page(s.handleProjectSend))
	mux.HandleFunc("GET /v1/projects/check", page(s.handleProjectCheck))
	mux.HandleFunc("GET /v1/projects/status/{owner}/{name}", page(func(w http.ResponseWriter, r *http.Request) {
		if st, ok := s.projectStatus(r.PathValue("owner") + "/" + r.PathValue("name")); ok {
			reply(w, http.StatusOK, st)
			return
		}
		fail(w, http.StatusNotFound, "Nobody has submitted this project here.")
	}))
	mux.HandleFunc("OPTIONS /v1/projects", page(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Methods", "POST")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /p/{owner}/{name}", s.handleProjectPage)
}

// repoName accepts "owner/name" or the address people copy from their browser. Nothing else gets further.
func repoName(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 300 {
		return "", false
	}
	low := strings.ToLower(raw)
	for _, start := range []string{"https://github.com/", "http://github.com/", "https://www.github.com/", "github.com/", "www.github.com/"} {
		if strings.HasPrefix(low, start) {
			raw = raw[len(start):]
			raw, _, _ = strings.Cut(raw, "?")
			raw, _, _ = strings.Cut(raw, "#")
			if parts := strings.Split(raw, "/"); len(parts) > 2 { // a page inside the repository
				raw = parts[0] + "/" + parts[1]
			}
			break
		}
	}
	raw = strings.TrimSuffix(strings.TrimSuffix(raw, "/"), ".git")
	return raw, teamfile.GoodRepo(raw)
}

// lookAt answers from memory or starts one look. ok is false when a limit was reached.
func (s *service) lookAt(repo, who string) (l *look, ok bool) {
	b := &s.board
	key := strings.ToLower(repo)
	b.mu.Lock()
	defer b.mu.Unlock()
	if l := b.looks[key]; l != nil {
		select {
		case <-l.done:
			keep := keepLook
			if l.err != nil {
				keep = keepBadLook
			}
			if s.now().Sub(l.at) < keep {
				return l, true
			}
		default:
			return l, true // under way
		}
	}
	if !s.limits.Allow("look|"+who, checksPerHour, time.Hour) || !s.limits.Allow("looks", looksPerHour, time.Hour) {
		return nil, false
	}
	if len(b.looks) >= maxRememberLook {
		for k, old := range b.looks {
			select {
			case <-old.done:
				delete(b.looks, k)
			default:
			}
		}
	}
	l = &look{done: make(chan struct{}), at: s.now()}
	b.looks[key] = l
	go func() {
		b.busy <- struct{}{}
		defer func() { <-b.busy; close(l.done) }()
		l.facts, l.err = b.gh.Inspect(repo, "")
		if l.err == nil {
			l.view = projcheck.Outlook(l.facts)
			l.facts.Files, l.facts.Configure = projcheck.Tree{}, nil // long, and not needed again
		}
	}()
	return l, true
}

func finished(l *look, within time.Duration) bool {
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-l.done:
		return true
	case <-t.C:
		return false
	}
}

func failLook(w http.ResponseWriter, err error) {
	var limit *projcheck.LimitError
	switch {
	case errors.As(err, &limit):
		reply(w, http.StatusServiceUnavailable, map[string]string{"code": "limit", "until": limit.Until.UTC().Format(time.RFC3339),
			"error": "GitHub only answers a limited number of questions per hour, and ours are used up. You can fill in the rest by hand, or try again later."})
	case errors.Is(err, projcheck.ErrNotFound):
		reply(w, http.StatusNotFound, map[string]string{"code": "missing", "error": "GitHub has no public repository with this address. Check the spelling. Private repositories cannot be added."})
	default:
		log.Printf("project check: %v", err)
		reply(w, http.StatusBadGateway, map[string]string{"code": "github", "error": "GitHub did not answer properly just now. Try again in a few minutes, or fill it in by hand."})
	}
}

const busyText = "Too many projects were looked up in the last hour. Try again later, or fill it in by hand."

func (s *service) handleProjectCheck(w http.ResponseWriter, r *http.Request) {
	repo, ok := repoName(r.URL.Query().Get("repo"))
	if !ok {
		reply(w, http.StatusBadRequest, map[string]string{"code": "address", "error": "Enter the address of a GitHub repository, such as https://github.com/owner/name."})
		return
	}
	l, ok := s.lookAt(repo, s.visitor(r))
	if !ok {
		reply(w, http.StatusTooManyRequests, map[string]string{"code": "busy", "error": busyText})
		return
	}
	if !finished(l, answerWithin) {
		reply(w, http.StatusAccepted, map[string]any{"reading": true})
		return
	}
	if l.err != nil {
		failLook(w, l.err)
		return
	}
	st, sent := s.projectStatus(l.facts.Repo)
	out := map[string]any{"facts": l.facts, "outlook": map[string]any{"state": l.view.State, "reason": l.view.Reason, "details": l.view.Details},
		"fileFound": l.facts.Team != nil, "fileProblem": l.facts.TeamProblem}
	if sent {
		out["status"] = st
	}
	reply(w, http.StatusOK, out)
}

func (s *service) handleProjectSend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Repo string `json:"repo"`
	}
	if !readJSON(w, r, 1<<10, &in) {
		return
	}
	repo, ok := repoName(in.Repo)
	if !ok {
		fail(w, http.StatusBadRequest, "Enter the address of a GitHub repository, such as https://github.com/owner/name.")
		return
	}
	who := s.visitor(r)
	l, ok := s.lookAt(repo, who)
	if !ok {
		reply(w, http.StatusTooManyRequests, map[string]string{"code": "busy", "error": busyText})
		return
	}
	if !finished(l, answerWithin) {
		reply(w, http.StatusAccepted, map[string]any{"reading": true})
		return
	}
	if l.err != nil {
		failLook(w, l.err)
		return
	}
	f := l.facts
	key := strings.ToLower(f.Repo)
	if _, there := s.board.sent.get(key); !there {
		if !s.limits.Allow("send|"+who, sendsPerDay, 24*time.Hour) || !s.limits.Allow("sends", everyoneSends, 24*time.Hour) || s.board.sent.size() >= maxSubmissions {
			reply(w, http.StatusTooManyRequests, map[string]string{"code": "busy", "error": "Too many projects were sent in today. Try again tomorrow. Your file can already go into the repository."})
			return
		}
		p := sentProject{Repo: f.Repo, RepoID: f.RepoID, Branch: f.Branch, Sent: s.now().UTC()}
		if err := s.board.sent.set(key, p); err != nil {
			log.Printf("project: %v", err)
			fail(w, http.StatusInternalServerError, "We could not save this. Try again in a few minutes.")
			return
		}
	}
	s.findFile(key)
	st, _ := s.projectStatus(f.Repo)
	reply(w, http.StatusOK, st)
}

// handleProjectNames is all the hourly job takes from this server: names of repositories that hold a team file.
func (s *service) handleProjectNames(w http.ResponseWriter, _ *http.Request) {
	type row struct {
		name string
		at   time.Time
	}
	rows, names := []row{}, []string{}
	s.board.sent.each(func(_ string, p sentProject) {
		if !p.Found.IsZero() {
			rows = append(rows, row{p.Repo, p.Found})
		}
	})
	sort.Slice(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
	for _, r := range rows {
		names = append(names, r.name)
	}
	reply(w, http.StatusOK, map[string]any{"repos": names})
}

type projectStatus struct {
	Repo    string   `json:"repo"`
	State   string   `json:"state"`
	Title   string   `json:"title"`
	Text    string   `json:"text"`
	Details []string `json:"details,omitempty"`
	Page    string   `json:"page"`
}

func (s *service) projectStatus(repo string) (projectStatus, bool) {
	key := strings.ToLower(repo)
	p, sent := s.board.sent.get(key)
	s.board.decMu.RLock()
	d, decided := s.board.dec[key]
	s.board.decMu.RUnlock()
	if !sent && !decided {
		return projectStatus{}, false
	}
	if decided {
		repo = d.Repo
	} else {
		repo = p.Repo
	}
	st := projectStatus{Repo: repo, State: d.State, Text: d.Reason, Details: d.Details, Page: "/p/" + repo}
	switch {
	case decided && d.State == projcheck.Listed && d.Held:
		st.Title = "Listed, newest code held back"
	case decided && d.State == projcheck.Listed:
		st.Title, st.Text = "Listed", "People can pick your project in DecompQuest and work on it."
	case decided && d.State == projcheck.Checking:
		st.Title = "Listed under “Coming later”"
	case decided && d.State == projcheck.NeedsLook:
		st.Title = "Needs a look"
	case decided && d.State == projcheck.Refused:
		st.Title = "Not listed"
	case decided && d.State == projcheck.Gone:
		st.Title = "Repository not found"
	case !p.Found.IsZero() && (!decided || d.Reason == "" || strings.HasPrefix(d.Reason, "Waiting")):
		st.State, st.Title, st.Text, st.Details = "reading", "Checking", "We found your file. The hourly check reads your project next. This usually takes less than two hours.", nil
	default:
		st.State, st.Title = projcheck.Waiting, "Waiting for the file"
		if st.Text == "" {
			st.Text = "Add " + teamfile.Name + " to the default branch of your repository. We look for it every few minutes."
		}
	}
	return st, true
}

// findFile looks for the team's file without using up GitHub's request limit.
func (s *service) findFile(key string) {
	p, ok := s.board.sent.get(key)
	if !ok {
		return
	}
	_, err := s.board.gh.File(p.Repo, p.Branch, teamfile.Name, teamfile.MaxBytes)
	switch {
	case (err == nil || errors.Is(err, projcheck.ErrTooBig)) && p.Found.IsZero():
		p.Found = s.now().UTC()
	case errors.Is(err, projcheck.ErrNotFound) && !p.Found.IsZero():
		p.Found = time.Time{}
	default:
		return
	}
	if err := s.board.sent.set(key, p); err != nil {
		log.Printf("project: %v", err)
	}
}

// followProjects looks for new team files and reads our own published decisions.
func (s *service) followProjects(ctx context.Context) {
	tick := time.NewTicker(projectsEvery)
	defer tick.Stop()
	for {
		s.followOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *service) followOnce(ctx context.Context) {
	b := &s.board
	if raw, err := b.gh.File(b.registry, "main", "registry/submissions.json", 4<<20); err == nil {
		var in struct {
			Projects []decision `json:"projects"`
		}
		if json.Unmarshal(raw, &in) == nil {
			next := map[string]decision{}
			for _, d := range in.Projects {
				if teamfile.GoodRepo(d.Repo) {
					next[strings.ToLower(d.Repo)] = d
					if teamfile.GoodRepo(d.Was) {
						next[strings.ToLower(d.Was)] = d
					}
				}
			}
			b.decMu.Lock()
			b.dec = next
			b.decMu.Unlock()
		}
	} else if !errors.Is(err, projcheck.ErrNotFound) {
		log.Printf("published decisions: %v", err)
	}
	b.sent.drop(func(p sentProject) bool { return p.Found.IsZero() && s.now().Sub(p.Sent) > keepWaiting })
	if err := b.sent.compact(); err != nil {
		log.Printf("projects: %v", err)
	}
	var keys []string
	b.sent.each(func(k string, _ sentProject) { keys = append(keys, k) }) // in no fixed order, so everyone gets a turn
	for i, k := range keys {
		if i >= followPerRound || ctx.Err() != nil {
			return
		}
		s.findFile(k)
	}
}

var projectTmpl = template.Must(template.New("project").Parse(pageStyle + `<title>{{.S.Title}} · {{.S.Repo}} · DecompQuest</title><main>
<p class="q"><a href="https://github.com/{{.S.Repo}}">{{.S.Repo}}</a></p><h1>{{.S.Title}}</h1><p>{{.S.Text}}</p>
{{if .S.Details}}<ul>{{range .S.Details}}<li class="plain">{{.}}</li>{{end}}</ul>{{end}}
<ol>{{range .Steps}}<li class="{{if .On}}on{{end}}{{if .Now}} now{{end}}">{{.Name}}</li>{{end}}</ol>
<p class="q">Your own file, decompquest.json, stays in charge. Change it to change your limits. Delete it, or set "paused" to true, to stop.
<a href="{{.Site}}/team-file.html">What each entry means</a></p></main>`))

func (s *service) handleProjectPage(w http.ResponseWriter, r *http.Request) {
	st, ok := s.projectStatus(r.PathValue("owner") + "/" + r.PathValue("name"))
	if !ok {
		page(w, http.StatusNotFound, noProjectTmpl, map[string]any{"Site": s.board.site})
		return
	}
	type step struct {
		Name    string
		On, Now bool
	}
	at := map[string]int{projcheck.Waiting: 1, "reading": 2, projcheck.Checking: 3, projcheck.Listed: 3}[st.State]
	last := "Listed"
	if st.State == projcheck.NeedsLook || st.State == projcheck.Refused || st.State == projcheck.Gone {
		at, last = 3, st.Title
	}
	steps := []step{{Name: "Sent in"}, {Name: "Your file in the repository"}, {Name: "Our check"}, {Name: last}}
	for i := range steps {
		steps[i].On, steps[i].Now = i < at || at == 3, i == at
	}
	page(w, http.StatusOK, projectTmpl, map[string]any{"S": st, "Steps": steps, "Site": s.board.site})
}

var noProjectTmpl = template.Must(template.New("noproject").Parse(pageStyle + `<title>Not submitted · DecompQuest</title><main>
<h1>This project has not been submitted</h1><p>Its own team can <a href="{{.Site}}/add.html">add it to DecompQuest</a>.</p></main>`))
