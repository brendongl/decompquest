package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/ghpr"
)

const batchSize = 3 // hand in once this many pieces are ready (or after 12 h)

var (
	handMu           sync.Mutex
	scanMu           sync.Mutex
	pendingScans     map[string]Project
	workingProjects  = map[string]int{} // includes preparation, guarded by stMu
	resetPending     = map[string]bool{}
	acceptedMu       sync.Mutex               // publish files and ready status together; always before stMu
	handRetry        = map[string]time.Time{} // after a failed hand-in, wait before trying again
	disableHandIn    bool
	disableHandInLog sync.Once
)

// Keep at most one scan in flight across scheduler ticks and worker pools.
// A pool can run for an hour. Keep requests for other projects even when
// the pool asks for another scan of its own project during an upload.
func scheduleHandIns(ps []Project) {
	scanMu.Lock()
	defer scanMu.Unlock()
	start := pendingScans == nil
	if start {
		if !beginUpdateActivity() {
			return
		}
		pendingScans = make(map[string]Project)
	}
	for _, p := range ps {
		pendingScans[p.ID] = p
	}
	if !start {
		return
	}
	go func() {
		handMu.Lock()
		defer handMu.Unlock()
		for {
			scanMu.Lock()
			if len(pendingScans) == 0 {
				pendingScans = nil
				endUpdateActivity()
				scanMu.Unlock()
				return
			}
			batch := pendingScans
			pendingScans = make(map[string]Project)
			scanMu.Unlock()
			for _, p := range batch {
				maybeHandIn(p)
			}
		}
	}()
}

// maybeHandIn sends ready pieces as ONE pull request per project (stacking onto the open PR).
// The caller holds handMu.
func maybeHandIn(p Project) {
	if disableHandIn {
		disableHandInLog.Do(func() { logf("hand-in disabled: verified work will stay local") })
		return
	}
	if time.Now().Before(handRetry[p.ID]) {
		return
	}
	if err := handIn(p, os.ReadFile); err != nil {
		handRetry[p.ID] = time.Now().Add(30 * time.Minute)
		logf("hand-in %s: %v", p.ID, err)
		liveLog("Hand-in failed, will retry later: " + tail(err.Error(), 160))
	}
}

// Capture the pieces and their overlay in one save-lock interval.
// DD verifies individual pieces later, without holding up other workers.
func captureBatch(p Project, readFile func(string) ([]byte, error)) ([]*Piece, map[string]*string, error) {
	acceptedMu.Lock()
	defer acceptedMu.Unlock()
	stMu.Lock()
	var ready, sent []*Piece
	oldest := time.Now()
	for _, pc := range st.Pieces {
		if pc.Project == p.ID && isDD(p) && pc.Status == "sent" {
			sent = append(sent, pc)
		}
		if pc.Project == p.ID && pc.Status == "ready" {
			ready = append(ready, pc)
			if pc.Updated.Before(oldest) {
				oldest = pc.Updated
			}
		}
	}
	stMu.Unlock()
	batch := batchSize
	if isDD(p) {
		batch = ddBatch
	}
	if len(ready) == 0 || (len(ready) < batch && time.Since(oldest) < 12*time.Hour) {
		return nil, nil, nil
	}
	files, err := acceptedSnapshot(p, readFile)
	if err != nil {
		return nil, nil, fmt.Errorf("could not read all verified files: %w", err)
	}
	return append(ready, sent...), files, nil
}

func handIn(p Project, readFile func(string) ([]byte, error)) error {
	if disableHandIn {
		return fmt.Errorf("hand-in disabled: verified work stays local")
	}
	ready, files, err := captureBatch(p, readFile)
	if err != nil || len(ready) == 0 {
		return err
	}
	c := getConfig()
	if isDD(p) {
		if c.HandIn != "github" || c.GitHubToken == "" {
			return fmt.Errorf("sign in to GitHub to hand in work for %s", p.Game)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		sub, sending, err := ddSubmission(ctx, p, ready, files)
		if err != nil {
			return err
		}
		res, err := (&ghpr.Client{Token: c.GitHubToken}).Submit(sub)
		if err != nil {
			return err
		}
		markSent(sending, res.PRURL)
		return nil
	}
	b, err := readFile(manifestPath(p.ID))
	if err != nil {
		return err
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("nothing to hand in")
	}
	var lines []string
	for _, pc := range ready {
		lines = append(lines, fmt.Sprintf("- `%s` in `%s` (%s)", pc.Pretty, pc.Source, pc.Title))
	}
	who := c.Nickname
	if c.HandIn == "github" && c.GitHubUser != "" {
		who = "@" + c.GitHubUser
	}
	body := fmt.Sprintf(`Matched %d function(s), contributed via [DecompQuest](%s) by **%s** (AI-assisted, %s).

%s

Checked locally before sending: clean rebuild, each function at 100%% in the objdiff report, no other
function got worse, no inline asm/pragma added, only source files changed. Please run the project's own
gate/CI as usual. Happy to have this closed if it doesn't fit the project.`, len(ready), projectHome, who, providerLabel(c), strings.Join(lines, "\n"))
	sub := ghpr.Submission{
		Upstream: p.Repo, BaseBranch: p.Branch, BaseCommit: m["__commit"],
		Branch: "sparecycles/" + branchSafe(c.Nickname) + "-" + strings.ToLower(strings.TrimPrefix(c.LinkCode, "owl-")), Files: files,
		Title:   fmt.Sprintf("Match %d function(s) via DecompQuest", len(ready)),
		Body:    body,
		Message: fmt.Sprintf("Match %d function(s)\n\n%s\n\nContributed via DecompQuest (AI-assisted).", len(ready), strings.Join(lines, "\n")),
	}
	var res ghpr.Result
	if c.HandIn == "github" {
		if c.GitHubToken == "" {
			return fmt.Errorf("not signed in to GitHub")
		}
		res, err = (&ghpr.Client{Token: c.GitHubToken}).Submit(sub)
	} else {
		res, err = botSubmit(c, p, sub, ready)
	}
	if err != nil {
		return err
	}
	markSent(ready, res.PRURL)
	return nil
}

// Caller holds acceptedMu. Check both the paths and the exact contents
// against the record saved with ready status, outside the work tree.
func acceptedSnapshot(p Project, readFile func(string) ([]byte, error)) (map[string]*string, error) {
	stMu.Lock()
	expected := st.Verified[p.ID]
	// Older DD batches have one known source per piece. These are independently
	// compiled again before submission. Standard overlays cannot be inferred.
	legacySources := map[string]bool{}
	legacyDeletes := map[string]bool{}
	if expected == nil {
		for _, pc := range st.Pieces {
			if pc.Project != p.ID || (pc.Status != "ready" && pc.Status != "sent") {
				continue
			}
			if !isDD(p) || !validDDSource(pc) {
				stMu.Unlock()
				return nil, fmt.Errorf("older work has no verification record and must be checked again")
			}
			legacySources[pc.Source] = true
			legacyDeletes["best/"+pc.Function+".c"] = true
		}
	}
	stMu.Unlock()
	files := map[string]*string{}
	var deleted []string
	root := acceptedDir(p.ID)
	err := filepath.Walk(root, func(abs string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if info.IsDir() {
			if rel == ".deleted.json" {
				return fmt.Errorf("expected a file for the deletion list")
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("expected an ordinary file at %s", rel)
		}
		if rel == ".deleted.json" {
			data, err := readFile(abs)
			if err != nil {
				return err
			}
			return json.Unmarshal(data, &deleted)
		}
		if (!safeDraftPath(rel) && rel != "configure.py") || (expected[rel] == "" && !legacySources[rel]) {
			return fmt.Errorf("unexpected file in verified work: %s", rel)
		}
		data, err := readFile(abs)
		if err != nil {
			return err
		}
		if !legacySources[rel] && expected[rel] != fmt.Sprintf("%x", sha256.Sum256(data)) {
			return fmt.Errorf("verified file has changed: %s", rel)
		}
		s := string(data)
		files[rel] = &s
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) < len(legacySources) {
		return nil, fmt.Errorf("missing source from an older batch")
	}
	for _, rel := range deleted {
		hash, recorded := expected[rel]
		_, duplicate := files[rel]
		if !safeDraftPath(rel) || duplicate || hash != "" || (!recorded && !legacyDeletes[rel]) {
			return nil, fmt.Errorf("unexpected deletion in verified work: %s", rel)
		}
		files[rel] = nil
	}
	if expected != nil && len(files) != len(expected) {
		return nil, fmt.Errorf("verified work is incomplete")
	}
	return files, nil
}

func markSent(pieces []*Piece, url string) {
	withState(func() {
		for _, pc := range pieces {
			pc.Status, pc.PRURL, pc.Note, pc.Updated = "sent", url, "Sent, waiting for the team to review", time.Now()
		}
	})
}

func providerLabel(c Config) string {
	switch c.Provider {
	case "codex":
		return "Codex"
	case "api":
		return c.APIVendor + "/" + c.APIModel
	}
	return "Claude Code"
}

// botSubmit sends the changed files to the shared relay, whose bot account opens the PR.
func botSubmit(c Config, p Project, s ghpr.Submission, ready []*Piece) (ghpr.Result, error) {
	enc := map[string]*string{}
	for k, v := range s.Files {
		if v != nil {
			e := base64.StdEncoding.EncodeToString([]byte(*v))
			enc[k] = &e
		} else {
			enc[k] = nil
		}
	}
	payload := map[string]any{"installId": c.InstallID, "code": c.LinkCode, "secret": c.LinkSecret, "nickname": c.Nickname, "project": p.ID,
		"upstream": s.Upstream, "baseBranch": s.BaseBranch, "baseCommit": s.BaseCommit, "files": enc,
		"title": s.Title, "body": s.Body, "message": s.Message, "pieces": len(ready)}
	b, _ := json.Marshal(payload)
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Post(strings.TrimRight(c.RelayURL, "/")+"/api/bot/submit", "application/json", bytes.NewReader(b))
	if err != nil {
		return ghpr.Result{}, err
	}
	defer resp.Body.Close()
	var out struct {
		PRURL string `json:"prUrl"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != 200 || out.PRURL == "" {
		return ghpr.Result{}, fmt.Errorf("bot hand-in failed: %s %s", resp.Status, out.Error)
	}
	return ghpr.Result{PRURL: out.PRURL}, nil
}

// prWatcher marks pieces accepted/declined when their PR is merged/closed.
func prWatcher() {
	for {
		time.Sleep(30 * time.Minute)
		refreshPRs()
	}
}

func refreshPRs() {
	stMu.Lock()
	urls := map[string]bool{}
	for _, pc := range st.Pieces {
		if pc.Status == "sent" && pc.PRURL != "" {
			urls[pc.PRURL] = true
		}
	}
	stMu.Unlock()
	for u := range urls {
		// https://github.com/owner/repo/pull/N
		parts := strings.Split(strings.TrimPrefix(u, "https://github.com/"), "/")
		if len(parts) < 4 {
			continue
		}
		var n int
		fmt.Sscan(parts[3], &n)
		state, err := (&ghpr.Client{Token: getConfig().GitHubToken}).PRState(parts[0]+"/"+parts[1], n)
		if err != nil || state == "open" {
			continue
		}
		var proj string
		withState(func() {
			for _, pc := range st.Pieces {
				if pc.PRURL == u && pc.Status == "sent" {
					proj = pc.Project
					if state == "merged" {
						pc.Status, pc.Note = "accepted", "Accepted by the team"
					} else {
						pc.Status, pc.Note = "declined", "The team closed it"
					}
					pc.Updated = time.Now()
				}
			}
		})
		if proj != "" {
			resetAfterPR(proj)
		}
	}
}

// ---------- GitHub sign-in (device flow: show a code, user types it on github.com) ----------

type DeviceFlow struct {
	UserCode  string `json:"userCode"`
	VerifyURL string `json:"verifyUrl"`
	Status    string `json:"status"` // waiting | done | error
	Error     string `json:"error,omitempty"`
}

var (
	devMu sync.Mutex
	dev   DeviceFlow
)

func startDeviceFlow() error {
	if githubClientID == "" {
		return fmt.Errorf("GitHub sign-in isn't configured in this build yet")
	}
	form := url.Values{"client_id": {githubClientID}, "scope": {"public_repo"}}
	req, _ := http.NewRequest("POST", "https://github.com/login/device/code", strings.NewReader(form.Encode()))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var d struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		Interval        int    `json:"interval"`
		Error           string `json:"error_description"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&d)
	if d.DeviceCode == "" {
		return fmt.Errorf("GitHub said: %s", d.Error)
	}
	devMu.Lock()
	dev = DeviceFlow{UserCode: d.UserCode, VerifyURL: d.VerificationURI, Status: "waiting"}
	devMu.Unlock()
	go openBrowser(d.VerificationURI)
	go func() {
		iv := time.Duration(max(d.Interval, 5)) * time.Second
		for i := 0; i < 180; i++ {
			time.Sleep(iv)
			f := url.Values{"client_id": {githubClientID}, "device_code": {d.DeviceCode}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}
			rq, _ := http.NewRequest("POST", "https://github.com/login/oauth/access_token", strings.NewReader(f.Encode()))
			rq.Header.Set("Accept", "application/json")
			rq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rs, err := http.DefaultClient.Do(rq)
			if err != nil {
				continue
			}
			var t struct {
				AccessToken string `json:"access_token"`
				Error       string `json:"error"`
			}
			_ = json.NewDecoder(rs.Body).Decode(&t)
			rs.Body.Close()
			if t.Error == "slow_down" {
				iv += 5 * time.Second
			}
			if t.AccessToken != "" {
				b, _ := githubAPI("GET", "user", nil, t.AccessToken)
				var u struct {
					Login string `json:"login"`
				}
				_ = json.Unmarshal(b, &u)
				withConfig(func(c *Config) { c.GitHubToken, c.GitHubUser, c.HandIn = t.AccessToken, u.Login, "github" })
				devMu.Lock()
				dev.Status = "done"
				devMu.Unlock()
				return
			}
			if t.Error == "expired_token" || t.Error == "access_denied" {
				devMu.Lock()
				dev.Status, dev.Error = "error", t.Error
				devMu.Unlock()
				return
			}
		}
	}()
	return nil
}

func deviceState() DeviceFlow {
	devMu.Lock()
	defer devMu.Unlock()
	return dev
}

// resetAfterPR: once nothing of ours is waiting (no ready or sent pieces), clear the accepted overlay and
// re-download, so the next pull request starts from the project's latest code and doesn't resend old work.
func resetAfterPR(id string) {
	handMu.Lock()
	defer handMu.Unlock()
	acceptedMu.Lock()
	defer acceptedMu.Unlock()
	// Workers can start and finish while we wait for an upload. Keep state
	// locked from the eligibility check through removal so none can start here.
	stMu.Lock()
	defer stMu.Unlock()
	if workingProjects[id] > 0 {
		resetPending[id] = true
		return
	}
	for _, pc := range st.Pieces {
		if pc.Project == id && (pc.Status == "ready" || pc.Status == "sent" || pc.Status == "working") {
			return
		}
	}
	if err := os.RemoveAll(acceptedDir(id)); err != nil {
		return
	}
	delete(st.Verified, id)
	_ = saveStateLocked()
	_ = os.Remove(manifestPath(id)) // workOnce downloads the latest code next time
}

var branchBad = regexp.MustCompile(`[^a-z0-9_-]+`)

func branchSafe(s string) string {
	b := strings.Trim(branchBad.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if b == "" {
		b = "helper"
	}
	if len(b) > 40 {
		b = b[:40]
	}
	return b
}
