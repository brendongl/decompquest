// Command sparecycles-relay is the small, self-hostable server behind the Spare Cycles online link.
//
// Each installed app connects OUT to the relay and long-polls for browser requests, so a dashboard can be
// opened from anywhere (https://<relay>/s/<code>/) without any port forwarding. The relay serves its own
// trusted copy of the dashboard UI (package webui) and only forwards /s/<code>/api/* calls to the app, always
// as JSON, so a hostile app can never run script on the relay's origin. It also collects opt-in community
// counts and can open pull requests through a shared bot account.
//
//	sparecycles-relay -listen :8080 -data ./data [-trust-proxy]
//	env: GITHUB_BOT_TOKEN (optional, enables bot hand-in), RELAY_PUBLIC_URL (shown on the landing page)
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sparecycles/sparecycles/internal/ghpr"
	"github.com/sparecycles/sparecycles/webui"
)

const (
	pollWait      = 25 * time.Second
	browserWait   = 30 * time.Second
	offlineAfter  = 60 * time.Second // agent not polled for this long = offline, fail fast
	maxBrowserBdy = 1 << 20
	maxReplyBody  = 16 << 20
	maxQueue      = 64   // per agent
	maxInflight   = 2000 // all browser requests waiting on agents
	maxPerIPConc  = 8    // concurrent /s/ API requests per client IP
	maxPerPoll    = 16
	maxCodes      = 200000
	maxStatsBody  = 64 << 10
	saveEvery     = 10 * time.Second

	maxSubmitBody  = 4 << 20 // JSON (base64 inflates ~4/3)
	maxSubmitFiles = 200
	maxSubmitBytes = 2 << 20 // decoded
	submitPerCode  = 6 * time.Hour
	submitPerIP    = 3 // per 6 h
	submitRepoDay  = 3

	defaultRegistry = "https://raw.githubusercontent.com/sparecycles/sparecycles/main/registry/projects.json"

	csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'"
)

var (
	codeRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{2,39}$`) // any code we may serve
	newCodeRe = regexp.MustCompile(`^[a-z]{2,12}-[A-Za-z0-9]{8,32}$`) // codes we accept for new registrations
	repoRe    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	shaRe     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	srcFileRe = regexp.MustCompile(`(?i)\.(c|cpp|cc|h|hpp|inc)$`)
	cfgFileRe = regexp.MustCompile(`^config/[^/]+/(symbols|splits)\.txt$`)
	nickBad   = regexp.MustCompile(`[^a-z0-9-]+`)
	dashesRe  = regexp.MustCompile(`-+`)
)

// ---------- persisted state ----------

type projStat struct {
	Finished int     `json:"finished"`
	Accepted int     `json:"accepted"`
	GainPct  float64 `json:"gainPct"`
}

type statEntry struct {
	Projects map[string]projStat `json:"projects"`
	Updated  time.Time           `json:"updated"`
}

type persisted struct {
	Codes       map[string]string      `json:"codes"`       // link code -> secret
	Stats       map[string]statEntry   `json:"stats"`       // link code -> latest counts
	LastSubmit  map[string]time.Time   `json:"lastSubmit"`  // link code -> last bot submission
	RepoSubmits map[string][]time.Time `json:"repoSubmits"` // upstream -> bot submissions in the last day
}

type store struct {
	mu    sync.Mutex
	path  string
	d     persisted
	dirty bool
}

func openStore(dir string) (*store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &store{path: filepath.Join(dir, "relay.json")}
	if b, err := os.ReadFile(s.path); err == nil {
		if err := json.Unmarshal(b, &s.d); err != nil {
			return nil, fmt.Errorf("%s: %w", s.path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if s.d.Codes == nil {
		s.d.Codes = map[string]string{}
	}
	if s.d.Stats == nil {
		s.d.Stats = map[string]statEntry{}
	}
	if s.d.LastSubmit == nil {
		s.d.LastSubmit = map[string]time.Time{}
	}
	if s.d.RepoSubmits == nil {
		s.d.RepoSubmits = map[string][]time.Time{}
	}
	return s, nil
}

// markDirty schedules a save (the saver loop writes at most every saveEvery). Caller holds s.mu.
func (s *store) markDirty() { s.dirty = true }

// saveLocked writes the state atomically now. Caller holds s.mu.
func (s *store) saveLocked() {
	s.dirty = false
	b, err := json.MarshalIndent(s.d, "", " ")
	if err != nil {
		log.Printf("save: %v", err)
		return
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		log.Printf("save: %v", err)
		return
	}
	if err := os.Rename(tmp, s.path); err != nil {
		log.Printf("save: %v", err)
	}
}

func (s *store) saver() {
	for range time.Tick(saveEvery) {
		s.flush()
	}
}

func (s *store) flush() {
	s.mu.Lock()
	if s.dirty {
		s.saveLocked()
	}
	s.mu.Unlock()
}

// checkPair reports whether code is registered with exactly this secret (constant-time compare).
func (s *store) checkPair(code, secret string) bool {
	if code == "" || secret == "" {
		return false
	}
	s.mu.Lock()
	known, ok := s.d.Codes[code]
	s.mu.Unlock()
	return ok && subtle.ConstantTimeCompare([]byte(known), []byte(secret)) == 1
}

// ---------- rate limiting (in memory; IPs are never written to disk) ----------

type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

// allow records a hit for key and reports whether it stays within n hits per window.
func (l *limiter) allow(key string, n int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	var keep []time.Time
	for _, t := range l.hits[key] {
		if now.Sub(t) < window {
			keep = append(keep, t)
		}
	}
	if len(keep) >= n {
		l.hits[key] = keep
		return false
	}
	l.hits[key] = append(keep, now)
	if len(l.hits) > 100000 { // crude memory bound
		for k, ts := range l.hits {
			if len(ts) == 0 || now.Sub(ts[len(ts)-1]) > 24*time.Hour {
				delete(l.hits, k)
			}
		}
	}
	return true
}

// undo removes the newest hit for key (used when the action failed for reasons not the caller's fault).
func (l *limiter) undo(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ts := l.hits[key]; len(ts) > 0 {
		l.hits[key] = ts[:len(ts)-1]
	}
}

// ---------- live agents (in memory) ----------

type browserReq struct {
	ID     string            `json:"id"`
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Header map[string]string `json:"header"`
	Body   string            `json:"body"` // base64
}

type agentReply struct {
	ID          string `json:"id"`
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
	SetCookie   string `json:"setCookie"`
	Location    string `json:"location"`
	Body        string `json:"body"` // base64
}

type agent struct {
	mu       sync.Mutex
	queue    []*browserReq
	notify   chan struct{} // buffered(1): something was queued
	waiters  map[string]chan agentReply
	lastPoll time.Time
}

type relay struct {
	st         *store
	botToken   string
	publicURL  string
	registry   string
	trustProxy bool

	amu    sync.Mutex
	agents map[string]*agent

	cmu      sync.Mutex
	inflight int
	perIP    map[string]int

	regLim   *limiter // new code registrations per IP
	badLim   *limiter // wrong-secret attempts per IP
	statsLim *limiter
	botLim   *limiter

	regMu    sync.Mutex
	allowed  map[string]string // upstream (lowercase) -> project id
	regFresh time.Time
}

func (rl *relay) clientIP(r *http.Request) string {
	if rl.trustProxy {
		if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
			return v
		}
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			return strings.TrimSpace(strings.Split(v, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (rl *relay) agentFor(code string) *agent {
	rl.amu.Lock()
	defer rl.amu.Unlock()
	a := rl.agents[code]
	if a == nil {
		a = &agent{notify: make(chan struct{}, 1), waiters: map[string]chan agentReply{}}
		rl.agents[code] = a
	}
	return a
}

func (rl *relay) existingAgent(code string) *agent {
	rl.amu.Lock()
	defer rl.amu.Unlock()
	return rl.agents[code]
}

func agentSecret(r *http.Request) string {
	if s := r.Header.Get("X-SC-Secret"); s != "" {
		return s
	}
	return r.URL.Query().Get("secret")
}

// checkAgent registers code->secret on first use (rate limited per IP) and verifies it afterwards.
func (rl *relay) checkAgent(w http.ResponseWriter, r *http.Request) (string, bool) {
	code, secret := r.URL.Query().Get("code"), agentSecret(r)
	if !codeRe.MatchString(code) || len(secret) < 12 || len(secret) > 128 {
		http.Error(w, "bad link code or key", http.StatusBadRequest)
		return "", false
	}
	ip := rl.clientIP(r)
	if rl.st.checkPair(code, secret) {
		return code, true
	}
	rl.st.mu.Lock()
	_, exists := rl.st.d.Codes[code]
	rl.st.mu.Unlock()
	if exists {
		if !rl.badLim.allow(ip, 30, time.Hour) {
			http.Error(w, "too many attempts, try again later", http.StatusTooManyRequests)
			return "", false
		}
		http.Error(w, "this link code belongs to another computer", http.StatusForbidden)
		return "", false
	}
	if !newCodeRe.MatchString(code) || len(secret) < 16 {
		http.Error(w, "please update Spare Cycles: this link code is too short", http.StatusBadRequest)
		return "", false
	}
	if !rl.regLim.allow(ip, 5, time.Hour) {
		http.Error(w, "too many new links from this network, try again in an hour", http.StatusTooManyRequests)
		return "", false
	}
	rl.st.mu.Lock()
	defer rl.st.mu.Unlock()
	if _, raced := rl.st.d.Codes[code]; raced {
		http.Error(w, "this link code belongs to another computer", http.StatusForbidden)
		return "", false
	}
	if len(rl.st.d.Codes) >= maxCodes {
		http.Error(w, "the link server is full", http.StatusServiceUnavailable)
		return "", false
	}
	rl.st.d.Codes[code] = secret
	rl.st.saveLocked() // registrations are rare and must survive a crash
	log.Printf("registered link %s", code)
	return code, true
}

func (rl *relay) handlePoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	code, ok := rl.checkAgent(w, r)
	if !ok {
		return
	}
	a := rl.agentFor(code)
	deadline := time.NewTimer(pollWait)
	defer deadline.Stop()
	for {
		a.mu.Lock()
		a.lastPoll = time.Now()
		if len(a.queue) > 0 {
			n := min(len(a.queue), maxPerPoll)
			out := append([]*browserReq(nil), a.queue[:n]...)
			a.queue = append([]*browserReq(nil), a.queue[n:]...)
			if len(a.queue) > 0 {
				select {
				case a.notify <- struct{}{}:
				default:
				}
			}
			a.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		a.mu.Unlock()
		select {
		case <-a.notify:
		case <-deadline.C:
			a.mu.Lock()
			a.lastPoll = time.Now()
			a.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (rl *relay) handleReply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	code := r.URL.Query().Get("code")
	if !rl.st.checkPair(code, agentSecret(r)) {
		http.Error(w, "unknown link code or key", http.StatusForbidden)
		return
	}
	var rep agentReply
	if err := json.NewDecoder(io.LimitReader(r.Body, maxReplyBody*2)).Decode(&rep); err != nil {
		http.Error(w, "bad reply", http.StatusBadRequest)
		return
	}
	a := rl.existingAgent(code)
	if a == nil {
		http.Error(w, "nobody is waiting for that (too late?)", http.StatusGone)
		return
	}
	a.mu.Lock()
	ch := a.waiters[rep.ID]
	delete(a.waiters, rep.ID)
	a.mu.Unlock()
	if ch == nil {
		http.Error(w, "nobody is waiting for that (too late?)", http.StatusGone)
		return
	}
	ch <- rep // buffered(1), never blocks
	w.WriteHeader(http.StatusNoContent)
}

// ---------- browser side ----------

var forwardHeaders = []string{"Cookie", "Content-Type", "Accept", "X-SC-Key"}

func secureHeaders(h http.Header) {
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer") // the ?k= key must not leak to other sites
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
}

func (rl *relay) handleBrowser(w http.ResponseWriter, r *http.Request) {
	secureHeaders(w.Header())
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/s/")
	code, sub, hasSlash := strings.Cut(rest, "/")
	if !codeRe.MatchString(code) {
		offlinePage(w, http.StatusGatewayTimeout)
		return
	}
	prefix := "/s/" + code + "/"
	if !hasSlash {
		target := prefix
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	if sub != "api" && !strings.HasPrefix(sub, "api/") {
		rl.serveUI(w, r, code, prefix, sub)
		return
	}
	rl.proxyAPI(w, r, code, prefix, sub)
}

// online reports whether code is registered and its app polled recently. Unknown and offline codes are
// deliberately indistinguishable to browsers.
func (rl *relay) online(code string) *agent {
	rl.st.mu.Lock()
	_, known := rl.st.d.Codes[code]
	rl.st.mu.Unlock()
	if !known {
		return nil
	}
	a := rl.existingAgent(code)
	if a == nil {
		return nil
	}
	a.mu.Lock()
	idle := time.Since(a.lastPoll) > offlineAfter
	a.mu.Unlock()
	if idle {
		return nil
	}
	return a
}

// serveUI serves the relay's own copy of the dashboard: real files by path, index.html for anything else.
func (rl *relay) serveUI(w http.ResponseWriter, r *http.Request, code, prefix, sub string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if rl.online(code) == nil {
		offlinePage(w, http.StatusGatewayTimeout)
		return
	}
	name := path.Clean("/" + sub)[1:]
	var data []byte
	if name != "" && !strings.HasPrefix(name, ".") {
		if st, err := fs.Stat(webui.FS, name); err == nil && !st.IsDir() {
			data, _ = fs.ReadFile(webui.FS, name)
		}
	}
	if data == nil {
		name = "index.html"
		b, err := fs.ReadFile(webui.FS, name)
		if err != nil {
			http.Error(w, "dashboard files missing from this relay build", http.StatusInternalServerError)
			return
		}
		data = b
	}
	// The app normally turns ?k=<key> into a cookie; it never sees this page, so the relay does the same
	// (scoped to this link). The app still checks the key on every API call.
	if k := r.URL.Query().Get("k"); k != "" && len(k) <= 128 && name == "index.html" {
		http.SetCookie(w, &http.Cookie{Name: "sc_key", Value: k, Path: prefix, MaxAge: 365 * 86400,
			HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: rl.isHTTPS(r)})
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	if name == "index.html" {
		w.Header().Set("Cache-Control", "no-store")
	} else if name == "sw.js" {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func (rl *relay) isHTTPS(r *http.Request) bool {
	return r.TLS != nil || (rl.trustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) ||
		strings.HasPrefix(rl.publicURL, "https://")
}

func apiErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (rl *relay) acquire(ip string) bool {
	rl.cmu.Lock()
	defer rl.cmu.Unlock()
	if rl.inflight >= maxInflight || rl.perIP[ip] >= maxPerIPConc {
		return false
	}
	rl.inflight++
	rl.perIP[ip]++
	return true
}

func (rl *relay) release(ip string) {
	rl.cmu.Lock()
	defer rl.cmu.Unlock()
	rl.inflight--
	if rl.perIP[ip]--; rl.perIP[ip] <= 0 {
		delete(rl.perIP, ip)
	}
}

func (rl *relay) proxyAPI(w http.ResponseWriter, r *http.Request, code, prefix, sub string) {
	a := rl.online(code)
	if a == nil {
		apiErr(w, http.StatusGatewayTimeout, "That computer is offline or asleep")
		return
	}
	ip := rl.clientIP(r)
	if !rl.acquire(ip) {
		apiErr(w, http.StatusTooManyRequests, "Too many requests at once, try again in a moment")
		return
	}
	defer rl.release(ip)

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBrowserBdy))
	if err != nil {
		apiErr(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}
	p := "/" + sub
	if r.URL.RawQuery != "" {
		p += "?" + r.URL.RawQuery
	}
	hdr := map[string]string{}
	for _, k := range forwardHeaders {
		if v := r.Header.Get(k); v != "" {
			hdr[k] = v
		}
	}
	if cs := r.Header.Values("Cookie"); len(cs) > 1 {
		hdr["Cookie"] = strings.Join(cs, "; ")
	}
	req := &browserReq{ID: randHex(12), Method: r.Method, Path: p, Header: hdr, Body: base64.StdEncoding.EncodeToString(body)}
	ch := make(chan agentReply, 1)

	a.mu.Lock()
	if len(a.queue) >= maxQueue {
		a.mu.Unlock()
		apiErr(w, http.StatusServiceUnavailable, "That computer is busy, try again in a moment")
		return
	}
	a.queue = append(a.queue, req)
	a.waiters[req.ID] = ch
	a.mu.Unlock()
	select {
	case a.notify <- struct{}{}:
	default:
	}

	cleanup := func() {
		a.mu.Lock()
		delete(a.waiters, req.ID)
		for i, q := range a.queue {
			if q == req {
				a.queue = append(a.queue[:i:i], a.queue[i+1:]...)
				break
			}
		}
		a.mu.Unlock()
	}
	t := time.NewTimer(browserWait)
	defer t.Stop()
	select {
	case rep := <-ch:
		writeReply(w, rep, prefix)
	case <-t.C:
		cleanup()
		apiErr(w, http.StatusGatewayTimeout, "That computer is offline or asleep")
	case <-r.Context().Done():
		cleanup()
	}
}

// writeReply passes an app's API answer to the browser. Whatever the app claims, it goes out as JSON with
// nosniff + CSP, so it can never be rendered as a page on the relay's origin.
func writeReply(w http.ResponseWriter, rep agentReply, prefix string) {
	body, err := base64.StdEncoding.DecodeString(rep.Body)
	if err != nil || len(body) > maxReplyBody {
		apiErr(w, http.StatusBadGateway, "That computer sent a broken answer")
		return
	}
	h := w.Header()
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(rep.ContentType)), "application/json") && len(body) > 0 && !json.Valid(body) {
		// not JSON: wrap it as a JSON string so it is still readable but never HTML/script
		b, _ := json.Marshal(map[string]string{"text": string(body)})
		body = b
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Disposition", "inline; filename=\"api.json\"")
	if rep.SetCookie != "" {
		h.Add("Set-Cookie", rewriteCookiePath(rep.SetCookie, prefix))
	}
	if loc := safeLocation(rep.Location, prefix); loc != "" {
		h.Set("Location", loc)
	}
	h.Set("Cache-Control", "no-store")
	status := rep.Status
	if status < 100 || status > 599 {
		status = http.StatusBadGateway
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// safeLocation keeps a redirect inside this link: app-absolute paths get the /s/<code>/ prefix, relative
// paths pass through, and anything pointing at another host is dropped.
func safeLocation(loc, prefix string) string {
	loc = strings.TrimSpace(loc)
	if loc == "" || strings.ContainsAny(loc, "\r\n\\") || strings.Contains(loc, "://") || strings.HasPrefix(loc, "//") ||
		strings.HasPrefix(strings.ToLower(loc), "javascript:") || strings.HasPrefix(strings.ToLower(loc), "data:") {
		return ""
	}
	if strings.HasPrefix(loc, "/") {
		return prefix + strings.TrimPrefix(loc, "/")
	}
	return loc
}

// rewriteCookiePath scopes a cookie set by an app to that app's /s/<code>/ prefix (and drops Domain).
func rewriteCookiePath(c, prefix string) string {
	c = strings.NewReplacer("\r", "", "\n", "").Replace(c)
	parts := strings.Split(c, ";")
	out := []string{strings.TrimSpace(parts[0])}
	for _, p := range parts[1:] {
		p = strings.TrimSpace(p)
		k := strings.ToLower(strings.TrimSpace(strings.SplitN(p, "=", 2)[0]))
		if p == "" || k == "path" || k == "domain" {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(append(out, "Path="+prefix), "; ")
}

var offlineTmpl = template.Must(template.New("o").Parse(`<!doctype html><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Spare Cycles</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#0f1117;color:#e7e9ee;
font:16px/1.5 system-ui,sans-serif;text-align:center;padding:1rem}h1{font-size:1.4rem}p{color:#9aa3b2}</style>
<div><div style="font-size:3rem">😴</div><h1>That computer is offline or asleep</h1>
<p>When it's back on, this page will work again. Try refreshing in a minute.</p></div>`))

func offlinePage(w http.ResponseWriter, code int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = offlineTmpl.Execute(w, nil)
}

// ---------- community stats ----------

func clampF(f, lo, hi float64) float64 {
	if f != f || f < lo { // NaN or low
		return lo
	}
	if f > hi {
		return hi
	}
	return f
}

func clampI(i, lo, hi int) int { return max(lo, min(i, hi)) }

func (rl *relay) handleStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if !rl.statsLim.allow(rl.clientIP(r), 20, time.Hour) {
		http.Error(w, "too many", http.StatusTooManyRequests)
		return
	}
	var in struct {
		Code     string              `json:"code"`
		Secret   string              `json:"secret"`
		Projects map[string]projStat `json:"projects"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxStatsBody)).Decode(&in); err != nil || len(in.Projects) > 200 {
		http.Error(w, "bad stats", http.StatusBadRequest)
		return
	}
	if !rl.st.checkPair(in.Code, in.Secret) {
		http.Error(w, "unknown link code or key", http.StatusForbidden)
		return
	}
	clean := map[string]projStat{}
	for id, s := range in.Projects {
		if len(id) == 0 || len(id) > 64 {
			continue
		}
		s.Finished = clampI(s.Finished, 0, 100000)
		s.Accepted = clampI(s.Accepted, 0, s.Finished)
		s.GainPct = clampF(s.GainPct, 0, 100)
		clean[id] = s
	}
	rl.st.mu.Lock()
	rl.st.d.Stats[in.Code] = statEntry{Projects: clean, Updated: time.Now().UTC()}
	rl.st.markDirty()
	rl.st.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

type community struct {
	Helpers int     `json:"helpers"`
	Games   int     `json:"games"`
	GainPct float64 `json:"gainPct"`
	Pieces  int     `json:"pieces"`
	// PerGame: % of each game's code moved by everyone together (project id -> %).
	PerGame map[string]float64 `json:"byGame"`
}

func (rl *relay) community() community {
	rl.st.mu.Lock()
	defer rl.st.mu.Unlock()
	c := community{PerGame: map[string]float64{}}
	games := map[string]bool{}
	for code, e := range rl.st.d.Stats {
		if _, ok := rl.st.d.Codes[code]; !ok {
			continue // only registered links count
		}
		finished := 0
		for id, p := range e.Projects {
			finished += p.Finished
			c.GainPct += p.GainPct
			c.PerGame[id] = min(100, c.PerGame[id]+p.GainPct)
			if p.Finished > 0 {
				games[id] = true
			}
		}
		if finished > 0 {
			c.Helpers++
		}
		c.Pieces += finished
	}
	c.Games = len(games)
	return c
}

func (rl *relay) handleCommunity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	_ = json.NewEncoder(w).Encode(rl.community())
}

// ---------- bot hand-in ----------

func submitErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func sanitizeNick(n string) string {
	n = nickBad.ReplaceAllString(strings.ToLower(strings.TrimSpace(n)), "-")
	n = strings.Trim(dashesRe.ReplaceAllString(n, "-"), "-")
	if len(n) > 30 {
		n = strings.Trim(n[:30], "-")
	}
	if n == "" {
		n = "helper"
	}
	return n
}

// allowedFile: only decompiled sources/headers, configure.py and a version's symbols/splits lists.
func allowedFile(p string) bool {
	if p == "" || len(p) > 300 || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00") || path.Clean(p) != p {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return p == "configure.py" || cfgFileRe.MatchString(p) || srcFileRe.MatchString(p)
}

// allowedProject checks upstream against the project list, refreshing it hourly.
func (rl *relay) allowedProject(upstream string) (string, bool, error) {
	rl.regMu.Lock()
	defer rl.regMu.Unlock()
	if rl.registry == "" {
		return "", true, nil
	}
	if rl.allowed == nil || time.Since(rl.regFresh) > time.Hour {
		var b []byte
		var err error
		if strings.HasPrefix(rl.registry, "http://") || strings.HasPrefix(rl.registry, "https://") {
			var resp *http.Response
			resp, err = (&http.Client{Timeout: 15 * time.Second}).Get(rl.registry)
			if err == nil {
				if resp.StatusCode != 200 {
					err = fmt.Errorf("%s", resp.Status)
				} else {
					b, err = io.ReadAll(io.LimitReader(resp.Body, 8<<20))
				}
				resp.Body.Close()
			}
		} else {
			b, err = os.ReadFile(rl.registry)
		}
		var ps []struct {
			ID   string `json:"id"`
			Repo string `json:"repo"`
		}
		if err == nil {
			err = json.Unmarshal(b, &ps)
		}
		if err == nil && len(ps) > 0 {
			rl.allowed = map[string]string{}
			for _, p := range ps {
				rl.allowed[strings.ToLower(p.Repo)] = p.ID
			}
			rl.regFresh = time.Now()
		} else if rl.allowed == nil {
			return "", false, fmt.Errorf("project list not available: %v", err)
		}
	}
	id, ok := rl.allowed[strings.ToLower(upstream)]
	return id, ok, nil
}

func (rl *relay) handleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		submitErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if rl.botToken == "" {
		submitErr(w, http.StatusServiceUnavailable, "the shared bot isn't set up on this link server; sign in with your own GitHub account instead")
		return
	}
	var in struct {
		Code       string             `json:"code"`
		Secret     string             `json:"secret"`
		Nickname   string             `json:"nickname"`
		Project    string             `json:"project"`
		Upstream   string             `json:"upstream"`
		BaseBranch string             `json:"baseBranch"`
		BaseCommit string             `json:"baseCommit"`
		Files      map[string]*string `json:"files"`
		Title      string             `json:"title"`
		Body       string             `json:"body"`
		Message    string             `json:"message"`
		Pieces     int                `json:"pieces"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxSubmitBody)).Decode(&in); err != nil {
		submitErr(w, http.StatusBadRequest, "bad request (too large?)")
		return
	}
	if !rl.st.checkPair(in.Code, in.Secret) {
		submitErr(w, http.StatusForbidden, "unknown link code or key: turn on the online link once so this computer is registered")
		return
	}
	if !repoRe.MatchString(in.Upstream) || in.BaseBranch == "" || len(in.BaseBranch) > 100 || !shaRe.MatchString(in.BaseCommit) {
		submitErr(w, http.StatusBadRequest, "bad project details")
		return
	}
	if len(in.Files) == 0 || len(in.Files) > maxSubmitFiles {
		submitErr(w, http.StatusBadRequest, fmt.Sprintf("no files, or more than %d files", maxSubmitFiles))
		return
	}
	if len(in.Title) > 200 || len(in.Body) > 20000 || len(in.Message) > 20000 || in.Title == "" {
		submitErr(w, http.StatusBadRequest, "title/body too long or empty")
		return
	}
	if id, ok, err := rl.allowedProject(in.Upstream); err != nil {
		submitErr(w, http.StatusServiceUnavailable, err.Error())
		return
	} else if !ok || (id != "" && in.Project != "" && id != in.Project) {
		submitErr(w, http.StatusForbidden, "that project isn't on the Spare Cycles list")
		return
	}
	files := map[string]*string{}
	total := 0
	for p, v := range in.Files {
		if !allowedFile(p) {
			submitErr(w, http.StatusBadRequest, "the bot only sends source files, configure.py and symbols/splits lists; not: "+p)
			return
		}
		if v == nil {
			files[p] = nil
			continue
		}
		dec, err := base64.StdEncoding.DecodeString(*v)
		if err != nil {
			submitErr(w, http.StatusBadRequest, "bad file content: "+p)
			return
		}
		if total += len(dec); total > maxSubmitBytes {
			submitErr(w, http.StatusBadRequest, "files too large (2 MB max per hand-in)")
			return
		}
		s := string(dec)
		files[p] = &s
	}

	// rate limits: per client IP (memory), per link code and per upstream (persisted); released on GitHub failure
	ip := rl.clientIP(r)
	if !rl.botLim.allow(ip, submitPerIP, submitPerCode) {
		submitErr(w, http.StatusTooManyRequests, "too many hand-ins from this network; try again later")
		return
	}
	now := time.Now()
	repoKey := strings.ToLower(in.Upstream)
	rl.st.mu.Lock()
	if t, ok := rl.st.d.LastSubmit[in.Code]; ok && now.Sub(t) < submitPerCode {
		rl.st.mu.Unlock()
		rl.botLim.undo(ip)
		submitErr(w, http.StatusTooManyRequests, fmt.Sprintf("one hand-in every %v per computer; try again after %s", submitPerCode, t.Add(submitPerCode).UTC().Format("15:04 UTC")))
		return
	}
	var recent []time.Time
	for _, t := range rl.st.d.RepoSubmits[repoKey] {
		if now.Sub(t) < 24*time.Hour {
			recent = append(recent, t)
		}
	}
	if len(recent) >= submitRepoDay {
		rl.st.mu.Unlock()
		rl.botLim.undo(ip)
		submitErr(w, http.StatusTooManyRequests, "this project already got its daily share of bot hand-ins; trying again tomorrow")
		return
	}
	prev, hadPrev := rl.st.d.LastSubmit[in.Code]
	rl.st.d.LastSubmit[in.Code] = now
	rl.st.d.RepoSubmits[repoKey] = append(recent, now)
	rl.st.saveLocked()
	rl.st.mu.Unlock()

	release := func() {
		rl.botLim.undo(ip)
		rl.st.mu.Lock()
		defer rl.st.mu.Unlock()
		if hadPrev {
			rl.st.d.LastSubmit[in.Code] = prev
		} else {
			delete(rl.st.d.LastSubmit, in.Code)
		}
		lst := rl.st.d.RepoSubmits[repoKey]
		for i, t := range lst {
			if t.Equal(now) {
				rl.st.d.RepoSubmits[repoKey] = append(lst[:i:i], lst[i+1:]...)
				break
			}
		}
		rl.st.saveLocked()
	}

	branch := "sparecycles/" + sanitizeNick(in.Nickname) + "-" + strings.Trim(nickBad.ReplaceAllString(strings.ToLower(in.Code), "-"), "-")
	res, err := (&ghpr.Client{Token: rl.botToken}).Submit(ghpr.Submission{
		Upstream: in.Upstream, BaseBranch: in.BaseBranch, BaseCommit: in.BaseCommit,
		Branch: branch, Files: files,
		Title: in.Title, Body: in.Body, Message: in.Message,
	})
	if err != nil {
		release()
		log.Printf("bot submit %s on %s: %v", in.Upstream, branch, err)
		submitErr(w, http.StatusBadGateway, "GitHub said: "+err.Error())
		return
	}
	log.Printf("bot submit %s on %s (%d pieces): %s", in.Upstream, branch, in.Pieces, res.PRURL)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"prUrl": res.PRURL})
}

// ---------- landing page ----------

var landingTmpl = template.Must(template.New("l").Parse(`<!doctype html><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Spare Cycles link server</title>
<style>body{margin:0;background:#0f1117;color:#e7e9ee;font:16px/1.5 system-ui,sans-serif;padding:2rem 1rem}
main{max-width:40rem;margin:auto}h1{font-size:1.6rem;margin:.2rem 0}p{color:#9aa3b2}
.g{display:grid;grid-template-columns:repeat(auto-fit,minmax(8rem,1fr));gap:.8rem;margin:1.5rem 0}
.c{background:#181b24;border:1px solid #262b38;border-radius:12px;padding:1rem}
.n{font-size:1.8rem;font-weight:700;color:#7ee0a1}.l{color:#9aa3b2;font-size:.85rem}a{color:#8ab4ff}</style>
<main><div style="font-size:2.4rem">🎮</div><h1>Spare Cycles</h1>
<p>Leftover AI usage, spent on rebuilding classic games. This is a link server: it lets people open their
Spare Cycles dashboard from their phone{{if .URL}} at <code>{{.URL}}/s/&lt;code&gt;/</code>{{end}}.</p>
<div class="g">
<div class="c"><div class="n">{{.C.Helpers}}</div><div class="l">helpers</div></div>
<div class="c"><div class="n">{{.C.Games}}</div><div class="l">games helped</div></div>
<div class="c"><div class="n">{{.C.Pieces}}</div><div class="l">pieces finished</div></div>
<div class="c"><div class="n">{{printf "%.2f" .C.GainPct}}%</div><div class="l">added in total</div></div>
</div>
<p>Counts come only from people who ticked "share stats". <a href="https://github.com/sparecycles/sparecycles">Get the app</a></p></main>`))

func (rl *relay) handleLanding(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = landingTmpl.Execute(w, map[string]any{"C": rl.community(), "URL": rl.publicURL})
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func main() {
	listen := flag.String("listen", envOr("RELAY_LISTEN", ":8080"), "address to listen on")
	data := flag.String("data", envOr("RELAY_DATA", "data"), "folder for relay.json")
	registry := flag.String("registry", envOr("RELAY_REGISTRY", defaultRegistry), "projects.json (URL or file) the bot may open PRs for; empty = any repo")
	trustProxy := flag.Bool("trust-proxy", os.Getenv("RELAY_TRUST_PROXY") == "1", "take the client IP from CF-Connecting-IP / X-Forwarded-For (only behind a proxy you control)")
	flag.Parse()

	st, err := openStore(*data)
	if err != nil {
		log.Fatal(err)
	}
	go st.saver()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-sig; st.flush(); os.Exit(0) }()

	rl := &relay{
		st: st, botToken: os.Getenv("GITHUB_BOT_TOKEN"), registry: *registry, trustProxy: *trustProxy,
		publicURL: strings.TrimRight(os.Getenv("RELAY_PUBLIC_URL"), "/"), agents: map[string]*agent{},
		perIP: map[string]int{}, regLim: newLimiter(), badLim: newLimiter(), statsLim: newLimiter(), botLim: newLimiter(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/poll", rl.handlePoll)
	mux.HandleFunc("/api/agent/reply", rl.handleReply)
	mux.HandleFunc("/api/stats", rl.handleStats)
	mux.HandleFunc("/api/community", rl.handleCommunity)
	mux.HandleFunc("/api/bot/submit", rl.handleSubmit)
	mux.HandleFunc("/s/", rl.handleBrowser)
	mux.HandleFunc("/", rl.handleLanding)

	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 120 * time.Second}
	log.Printf("sparecycles-relay on %s (data %s, %d links, bot %v, trust-proxy %v)", *listen, *data, len(st.d.Codes), rl.botToken != "", *trustProxy)
	log.Fatal(srv.ListenAndServe())
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
