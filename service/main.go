// Command decompquest-service is the small public server behind "Report a problem" and the community counter.
//
// It keeps reports in a queue, files them as GitHub issues with a token that can only touch issues, shows each
// reporter how their report is doing, and adds up opt-in counts for the website. See docs/service.md.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sparecycles/sparecycles/internal/ghpr"
	"github.com/sparecycles/sparecycles/internal/projcheck"
	"github.com/sparecycles/sparecycles/internal/ratelimit"
)

type config struct {
	repo         string
	ipHeader     string // header set by our own reverse proxy; empty = the connecting address
	issuesPerDay int
}

type service struct {
	cfg      config
	now      func() time.Time
	projects map[string]bool
	repos    []string // the projects' own repositories, the only ones a report may name

	reportMu sync.Mutex
	problems *journal[problem]
	tickets  *journal[ticket]
	taken    map[string]string // today's reports by sender and content -> ticket
	takenDay string
	wake     chan struct{}
	tracker  *tracker // nil = reports only wait in the queue
	stopMu   sync.Mutex
	stopped  string

	countMu sync.Mutex
	counts  *journal[countEntry]
	cached  totals

	limits  *ratelimit.Limiter
	saltMu  sync.Mutex
	salt    []byte
	saltDay string

	board board
}

func newService(dir string, cfg config, projects map[string]bool, repos []string) (*service, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &service{cfg: cfg, now: time.Now, projects: projects, repos: repos, wake: make(chan struct{}, 1), limits: ratelimit.New()}
	var err error
	if s.problems, err = openJournal[problem](dir, "problems.jsonl"); err != nil {
		return nil, err
	}
	if s.tickets, err = openJournal[ticket](dir, "tickets.jsonl"); err != nil {
		return nil, err
	}
	if s.counts, err = openJournal[countEntry](dir, "counts.jsonl"); err != nil {
		return nil, err
	}
	return s, s.board.open(dir)
}

// visitor turns the sender's address into a keyed hash. The key exists only in memory and changes every day, so
// the hash cannot be turned back into an address or linked to another day. It is never written to disk or logged.
func (s *service) visitor(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.cfg.ipHeader != "" {
		// The last value of the last line is the one our own proxy added; everything before it is the sender's claim.
		parts := strings.Split(strings.Join(r.Header.Values(s.cfg.ipHeader), ","), ",")
		if v := strings.TrimSpace(parts[len(parts)-1]); v != "" {
			if _, err := netip.ParseAddr(v); err == nil {
				host = v
			}
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap().WithZone("")
		if ip.Is6() { // one home network has a whole /64
			if p, err := ip.Prefix(64); err == nil {
				ip = p.Addr()
			}
		}
		host = ip.String()
	}
	day := s.now().UTC().Format("2006-01-02")
	s.saltMu.Lock()
	if s.saltDay != day {
		s.salt = make([]byte, 32)
		if _, err := rand.Read(s.salt); err != nil {
			panic(err)
		}
		s.saltDay = day
	}
	mac := hmac.New(sha256.New, s.salt)
	s.saltMu.Unlock()
	mac.Write([]byte(host))
	return string(mac.Sum(nil))
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}

// readJSON accepts one small JSON object with exactly the expected fields. Web pages cannot post here: this
// content type needs a cross-origin permission that is never given.
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		fail(w, http.StatusUnsupportedMediaType, "Send this from the DecompQuest app.")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	err := d.Decode(v)
	if err == nil {
		if _, extra := d.Token(); extra != io.EOF {
			err = errors.New("extra data")
		}
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		fail(w, http.StatusRequestEntityTooLarge, "This is too long.")
		return false
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "This is not in the expected form. Update DecompQuest and try again.")
		return false
	}
	return true
}

func (s *service) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/reports", s.handleReport)
	mux.HandleFunc("GET /v1/reports/{id}", func(w http.ResponseWriter, r *http.Request) {
		st, ok := s.statusOf(r.PathValue("id"))
		if !ok {
			fail(w, http.StatusNotFound, "There is no report with this link.")
			return
		}
		reply(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /v1/counts", s.handleCount)
	mux.HandleFunc("GET /v1/totals", s.handleTotals)
	s.projectRoutes(mux)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /r/{id}", s.handlePage)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		s.countMu.Lock()
		t := s.totalsLocked(s.now().UTC())
		s.countMu.Unlock()
		page(w, http.StatusOK, homeTmpl, t)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Robots-Tag", "noindex")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

func (s *service) handleHealth(w http.ResponseWriter, _ *http.Request) {
	waiting := 0
	s.problems.each(func(_ string, p problem) {
		if p.State == stateWaiting || p.State == stateFiling {
			waiting++
		}
	})
	filing := s.filingState()
	err := errors.Join(s.problems.health(), s.tickets.health(), s.counts.health(), s.board.sent.health())
	code := http.StatusOK
	if err != nil {
		code = http.StatusServiceUnavailable
	}
	reply(w, code, map[string]any{"ok": err == nil, "storage": err == nil, "filing": filing, "waiting": waiting})
}

const pageStyle = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<style>body{margin:0;background:#0f1020;color:#eef0ff;font:17px/1.55 system-ui,sans-serif}main{max-width:34rem;margin:0 auto;padding:12vh 1.4rem 3rem}
h1{font-size:1.9rem;line-height:1.2;margin:.2rem 0 .6rem}p{margin:.5rem 0}.q{color:#9aa0c8}a{color:#ffb547}
ol{list-style:none;margin:2rem 0;padding:0}li{position:relative;padding:0 0 1.4rem 2rem;color:#9aa0c8}li:last-child{padding-bottom:0}
ul{margin:1.2rem 0;padding-left:1.2rem;color:#eef0ff}ul li{padding:0 0 .4rem;color:inherit}ul li:before,ul li:after{display:none}
li:before{content:"";position:absolute;left:0;top:.42rem;width:.8rem;height:.8rem;border-radius:3px;background:#2c3157}
li:not(:last-child):after{content:"";position:absolute;left:.35rem;top:1.5rem;bottom:-.1rem;width:2px;background:#2c3157}
li.on{color:#eef0ff}li.on:before{background:#7cf2c4}li.now{font-weight:650}</style>`

var statusTmpl = template.Must(template.New("status").Parse(pageStyle + `<title>{{.S.Title}} · DecompQuest report</title><main>
<p class="q">Your DecompQuest report</p><h1>{{.S.Title}}</h1><p>{{.S.Detail}}</p>
<ol>{{range .Steps}}<li class="{{if .On}}on{{end}}{{if .Now}} now{{end}}">{{.Name}}</li>{{end}}</ol>
{{if gt .S.Reports 1}}<p class="q">{{.S.Reports}} reports describe this problem.</p>{{end}}
{{if .S.Issue}}<p><a href="{{.S.Issue}}">Follow the work on GitHub</a></p>{{end}}
<p class="q">Sent on {{.S.Received.Format "2 January 2006"}}. You can find this link again in DecompQuest under Settings.</p></main>`))

var missingTmpl = template.Must(template.New("missing").Parse(pageStyle + `<title>No report here · DecompQuest</title><main>
<h1>There is no report with this link</h1><p>Check that the whole link was copied. You can find it again in DecompQuest under Settings.</p></main>`))

var homeTmpl = template.Must(template.New("home").Parse(pageStyle + `<title>DecompQuest reports and totals</title><main>
<h1>DecompQuest reports and totals</h1><p>This server takes problem reports from the DecompQuest app and adds up the counts people choose to share.</p>
<p class="q">{{.Contributors}} people sharing · {{.Verified}} pieces verified · {{.Accepted}} accepted by game projects</p>
<p><a href="/v1/totals">Totals as data</a></p></main>`))

func page(w http.ResponseWriter, code int, t *template.Template, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = t.Execute(w, data)
}

func (s *service) handlePage(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusOf(r.PathValue("id"))
	if !ok {
		page(w, http.StatusNotFound, missingTmpl, nil)
		return
	}
	type step struct {
		Name    string
		On, Now bool
	}
	at := map[string]int{"received": 0, stateWorking: 1, statePerson: 1, stateFixed: 2}[st.State]
	last := "Fixed"
	if st.FixedIn != "" {
		last = "Fixed in " + st.FixedIn
	}
	steps := []step{{Name: "Received"}, {Name: "Being worked on"}, {Name: last}}
	if st.State == statePerson {
		steps[1].Name = "Waiting for a person"
	}
	if st.State == stateClosed {
		at, steps = 1, []step{{Name: "Received"}, {Name: "Closed without a change"}}
	}
	for i := range steps {
		steps[i].On, steps[i].Now = i <= at, i == at
	}
	page(w, http.StatusOK, statusTmpl, map[string]any{"S": st, "Steps": steps})
}

// run files and follows reports until ctx ends.
func (s *service) run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	tidied := s.now()
	for {
		s.fileWaiting()
		s.follow()
		if s.now().Sub(tidied) > 24*time.Hour {
			tidied = s.now()
			s.countMu.Lock()
			err := errors.Join(s.expire(), s.counts.compact())
			s.countMu.Unlock()
			if err != nil {
				log.Printf("tidy up: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wake:
		}
	}
}

func loadProjects(path string) (ids map[string]bool, repos []string, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var list []struct {
		ID   string `json:"id"`
		Repo string `json:"repo"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, nil, err
	}
	ids = map[string]bool{}
	for _, p := range list {
		if p.ID != "" {
			ids[p.ID] = true
			repos = append(repos, p.Repo)
		}
	}
	if len(ids) == 0 {
		return nil, nil, errors.New("the project list is empty")
	}
	return ids, repos, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func main() {
	check := flag.Bool("check", false, "ask the running server for its health and exit")
	flag.Parse()
	listen := env("DQ_LISTEN", ":8080")
	if *check {
		_, port, _ := net.SplitHostPort(listen)
		resp, err := (&http.Client{Timeout: 4 * time.Second}).Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil || resp.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	perDay, err := strconv.Atoi(env("DQ_ISSUES_PER_DAY", "12"))
	if err != nil || perDay < 1 || perDay > 200 {
		log.Fatal("DQ_ISSUES_PER_DAY must be a number from 1 to 200")
	}
	cfg := config{repo: os.Getenv("DQ_REPO"), ipHeader: os.Getenv("DQ_CLIENT_IP_HEADER"), issuesPerDay: perDay}
	if h := cfg.ipHeader; h != "" && !strings.EqualFold(h, "CF-Connecting-IP") && !strings.EqualFold(h, "X-Forwarded-For") {
		log.Fatal("DQ_CLIENT_IP_HEADER must be CF-Connecting-IP, X-Forwarded-For or empty")
	}
	projects, repos, err := loadProjects(env("DQ_PROJECTS", "registry/projects.json"))
	if err != nil {
		log.Fatalf("project list: %v", err)
	}
	s, err := newService(env("DQ_DATA", "data"), cfg, projects, append(repos, cfg.repo))
	if err != nil {
		log.Fatal(err)
	}
	s.board.site = strings.TrimSuffix(env("DQ_SITE", "https://decompquest.com"), "/")
	s.board.gh = projcheck.NewGitHub(os.Getenv("DQ_READ_TOKEN"))
	s.board.gh.MaxTree = 8 << 20 // this server has little memory
	s.board.registry = env("DQ_REPO", "brendongl/decompquest")
	if token := os.Getenv("DQ_GITHUB_TOKEN"); token != "" {
		if !repoRe.MatchString(cfg.repo) {
			log.Fatal("DQ_REPO must be owner/name when DQ_GITHUB_TOKEN is set")
		}
		s.tracker = &tracker{gh: &ghpr.Client{Token: token}, repo: cfg.repo, pickup: os.Getenv("DQ_AGENT_PICKUP") == "1",
			trusted: strings.FieldsFunc(os.Getenv("DQ_TRUSTED_LOGINS"), func(r rune) bool { return r == ',' || r == ' ' })}
		s.tracker.start()
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	done := make(chan struct{})
	go func() { s.run(ctx); close(done) }()
	go s.followProjects(ctx)
	srv := &http.Server{Addr: listen, Handler: s.routes(), ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second,
		IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	go func() {
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(stop)
	}()
	log.Printf("decompquest-service on %s, %d projects, filing %s", listen, len(projects), s.filingState())
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-done
}
