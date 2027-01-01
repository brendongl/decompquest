package main

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/ghpr"
	"github.com/sparecycles/sparecycles/internal/recipes"
)

const (
	gatherTime  = 12 * time.Hour // send a smaller batch when the oldest piece has waited this long
	settleTime  = 24 * time.Hour
	landedDays  = 14 // how long a closed pull request is watched for work the team used anyway
	landedEvery = 6 * time.Hour
	yoursText   = "Waiting: your last pull request for this game is still being reviewed."
)

var (
	handMu           sync.Mutex // the accepted folder and everything that is being sent
	disableHandIn    bool
	disableHandInLog sync.Once

	waitMu    sync.Mutex
	handWait  = map[string]*waitError{}        // why a project's work is waiting
	pieceWait = map[string]map[string]string{} // project -> piece -> its own reason
	handRetry = map[string]time.Time{}         // do not look again before this
	settleGap = 4 * time.Second                // time for GitHub's list to catch up
	prMu      sync.Mutex
	landedAt  = map[string]time.Time{} // closed pull request -> last look; guarded by prMu
)

func setWait(id string, w *waitError, pieces map[string]string) {
	waitMu.Lock()
	defer waitMu.Unlock()
	delete(handWait, id)
	delete(handRetry, id)
	if w != nil {
		handWait[id] = w
		handRetry[id] = time.Now().Add(max(w.Retry, 0))
	}
	if pieces != nil || w == nil {
		pieceWait[id] = pieces
	}
}

// tryHandInSoon forgets the current wait, after the user changed something that matters.
func tryHandInSoon(id string) {
	setWait(id, nil, nil)
	select {
	case shiftWake <- struct{}{}:
	default:
	}
}

func readyPieces(id string) []*Piece {
	stMu.Lock()
	defer stMu.Unlock()
	var ready []*Piece
	for _, pc := range st.Pieces {
		if pc.Project == id && pc.Status == "ready" {
			ready = append(ready, pc)
		}
	}
	return ready
}

// handInGate checks everything that needs no network: this build, the team's rules and the user's
// own choice. nil means sending is allowed.
func handInGate(p Project) *waitError {
	rules, c, choice := policyFor(p), getConfig(), loadChoices()
	switch {
	case disableHandIn:
		return &waitError{Code: "disabled", Text: "This version keeps all finished work on this computer."}
	case rules.unreadable:
		return &waitError{Code: "rules", Text: "This version cannot read this team's rules. Update DecompQuest. Your work stays safe on this computer."}
	case !rules.agreed():
		return &waitError{Code: "consent", Text: "This game's team has not agreed to receive DecompQuest work yet. It stays safe on this computer."}
	case rules.Paused:
		why := "Waiting: this team has paused DecompQuest work."
		if rules.PauseReason != "" {
			why = "Waiting: this team has paused DecompQuest work (" + strings.TrimRight(rules.PauseReason, ".") + ")."
		}
		return &waitError{Code: "paused", Text: why}
	case rules.ClaimIssue:
		return &waitError{Code: "rules", Text: "This game's team wants each file claimed on GitHub first. This version cannot do that yet, so your work stays safe on this computer."}
	case rules.ExtraCheck != "":
		return &waitError{Code: "rules", Text: "This game's team wants another check first, which this version cannot do yet. Your work stays safe on this computer."}
	case choice.saidYes(p, c.GitHubUser) && c.GitHubToken != "":
		return nil
	case choice.saidYes(p, c.GitHubUser):
		return &waitError{Code: "signin", Text: "Waiting: sign in to GitHub again to send this work."}
	case !choice.Later[p.ID].IsZero():
		return &waitError{Code: "kept", Text: "Kept on this computer, as you chose. You can send it any time."}
	}
	return &waitError{Code: "ask", Text: "Ready to send. Nothing leaves this computer until you say yes."}
}

// maybeHandIn sends finished pieces when the team, the user and the project's open pull requests all
// allow it. Otherwise the work waits here and the dashboard says why.
func maybeHandIn(p Project) {
	if disableHandIn {
		disableHandInLog.Do(func() { logf("hand-in disabled: verified work will stay local") })
		return
	}
	ready := readyPieces(p.ID)
	if len(ready) == 0 && !hasUnsettled(p.ID) {
		return
	}
	waitMu.Lock()
	early := time.Now().Before(handRetry[p.ID])
	waitMu.Unlock()
	if early {
		return
	}
	handMu.Lock()
	defer handMu.Unlock()
	if err := settle(p); err != nil {
		setWait(p.ID, checkProblem(err), nil)
		return
	}
	if ready = readyPieces(p.ID); len(ready) == 0 {
		return
	}
	err := handIn(p, ready)
	var wait *waitError
	switch {
	case err == nil:
		setWait(p.ID, nil, nil)
	case errors.As(err, &wait):
		if wait.Code == "signin" && getConfig().GitHubToken != "" {
			withConfig(func(c *Config) { c.GitHubToken = "" }) // GitHub refused it
		}
		setWait(p.ID, wait, nil)
	default:
		logf("hand-in %s: %v", p.ID, err)
		liveLogFor(p.ID)("Hand-in failed, will retry later: " + tail(err.Error(), 160))
		setWait(p.ID, &waitError{Code: "check", Text: "Waiting: sending did not work this time. Your work is safe and it will be tried again in half an hour.", Retry: 30 * time.Minute}, nil)
	}
}

func handIn(p Project, ready []*Piece) error {
	if disableHandIn {
		return fmt.Errorf("hand-in disabled: verified work stays local")
	}
	if w := handInGate(p); w != nil {
		return w
	}
	if err := refreshRules(p); err != nil {
		return &waitError{Code: "check", Text: "Waiting: the team's current rules could not be read. Nothing is sent until they can.", Retry: policyRetry}
	}
	if w := handInGate(p); w != nil { // the rules may have changed just now
		return w
	}
	if len(ownPulls(p.ID)) > 0 { // find out what became of the last batch before sending another
		refreshPRs()
		for url := range ownPulls(p.ID) {
			return &waitError{Code: "yours", Text: yoursText, URL: url, Retry: 10 * time.Minute}
		}
		ready = readyPieces(p.ID)
	}
	rules, user := policyFor(p), getConfig().GitHubUser
	work, err := readOpenWork(p, 0)
	if err != nil {
		return checkProblem(err)
	}
	if adoptOwnPull(p, work, ready, user) {
		return nil
	}
	if w := roomFor(work, rules, user); w != nil {
		return w
	}
	sub, sending, err := buildSubmission(p, work, ready, rules)
	if err != nil {
		return err
	}
	sub.Branch = branchName(rules, user, sending)
	for _, pc := range ready { // from a try that got no clear answer and, as we now know, no pull request
		if pc.Branch != "" && !slices.Contains(sub.Drop, pc.Branch) {
			sub.Drop = append(sub.Drop, pc.Branch)
		}
	}
	sub.Body += "\n\n" + handInMarker
	sub.User, sub.Refresh = user, false
	sub.BeforeOpen = func() error { // making the branch took a while: look once more
		if err := refreshRules(p); err != nil {
			return checkProblem(err)
		}
		if w := handInGate(p); w != nil {
			return w
		}
		now, err := readOpenWork(p, 0)
		if err != nil {
			return checkProblem(err)
		}
		if w := roomFor(now, policyFor(p), user); w != nil {
			return w
		}
		taken := now.covered(user)
		for rel := range sub.Files {
			if why := taken(rel); why != "" {
				return &waitError{Code: "claimed", Text: why, Retry: 10 * time.Minute}
			}
		}
		return nil
	}
	withState(func() { // if the app stops right after GitHub said yes, the branch name finds the pull request again
		for _, pc := range ready {
			pc.Branch = ""
		}
		for _, pc := range sending {
			pc.Branch = sub.Branch
		}
	})
	res, err := githubClient().Submit(sub)
	if err != nil {
		var wait *waitError
		if errors.As(err, &wait) {
			return wait
		}
		if code := ghpr.StatusCode(err); code == 401 {
			return checkProblem(err)
		}
		var no *ghpr.RefusedError
		if errors.As(err, &no) {
			logf("%s: GitHub refused the pull request: %v", p.ID, err)
			withState(func() {
				for _, pc := range sending {
					pc.Branch = "" // removed already
				}
			})
			return &waitError{Code: "refused", Text: "Waiting: GitHub did not accept the pull request. Your work is safe here and is tried again tomorrow.", Retry: 24 * time.Hour}
		}
		var limit *ghpr.RateLimitError
		if errors.As(err, &limit) {
			return checkProblem(err)
		}
		return err
	}
	markSent(sending, res.PRURL, sub.Files)
	if err := settle(p); err != nil {
		logf("%s: could not check for a second pull request yet: %v", p.ID, err) // tried again on the next round
	}
	return nil
}

// roomFor applies the limits: one open pull request per user, and the team's ceiling for everybody.
func roomFor(w openWork, rules launchEntry, user string) *waitError {
	open := w.decompQuest()
	for _, pull := range open {
		if strings.EqualFold(pull.User.Login, user) {
			return &waitError{Code: "yours", Text: yoursText, URL: pull.URL, Retry: 10 * time.Minute}
		}
	}
	if len(open) >= rules.MaxOpen {
		return &waitError{Code: "full", Text: fullText(len(open), rules.MaxOpen), Retry: spread(10 * time.Minute)}
	}
	return nil
}

// adoptOwnPull finds a pull request that was opened just before the app stopped or lost its connection.
func adoptOwnPull(p Project, w openWork, ready []*Piece, user string) bool {
	for _, pull := range w.decompQuest() {
		if !strings.EqualFold(pull.User.Login, user) {
			continue
		}
		var mine []*Piece
		for _, pc := range ready {
			if pc.Branch != "" && pc.Branch == pull.Head.Ref {
				mine = append(mine, pc)
			}
		}
		if len(mine) > 0 {
			markSent(mine, pull.URL, nil)
			return true
		}
	}
	return false
}

// buildSubmission chooses the next batch, oldest first, and prepares its files.
func buildSubmission(p Project, work openWork, ready []*Piece, rules launchEntry) (ghpr.Submission, []*Piece, error) {
	var none ghpr.Submission
	taken := work.covered(getConfig().GitHubUser)
	gather := func(chosen []*Piece) *waitError {
		oldest := time.Now()
		for _, pc := range chosen {
			if pc.Updated.Before(oldest) {
				oldest = pc.Updated
			}
		}
		if len(chosen) < rules.Batch && time.Since(oldest) < gatherTime {
			return &waitError{Code: "gather", Text: fmt.Sprintf("Waiting: sent together once %d pieces are ready, or after 12 hours.", rules.Batch), Retry: 5 * time.Minute}
		}
		return nil
	}
	claimed := &waitError{Code: "claimed", Retry: 10 * time.Minute}
	if isDD(p) {
		blocked := map[string]string{}
		var chosen []*Piece
		for _, pc := range ready {
			if why := taken(pc.Source); why != "" {
				blocked[pc.ID] = why
			} else if len(chosen) < rules.Batch {
				chosen = append(chosen, pc)
			}
		}
		setPieceWait(p.ID, blocked)
		if len(chosen) == 0 {
			claimed.Text = blocked[ready[0].ID]
			return none, nil, claimed
		}
		if w := gather(chosen); w != nil {
			return none, nil, w
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		return ddSubmission(ctx, p, chosen)
	}
	recheck := &waitError{Code: "recheck", Text: "Waiting: the team's code moved on. Your pieces are checked against it when your next shift runs, then sent.", Retry: time.Minute}
	outdated := &waitError{Code: "recheck", Text: "Waiting: the team changed the same files. DecompQuest needs an update for this game first.", Retry: time.Hour}
	if err := recordVerified(p.ID); err != nil { // only pieces the queue does not know yet
		return none, nil, err
	}
	ledMu.Lock()
	queue := loadLedger(p.ID)
	ledMu.Unlock()
	_, pinned := recipes.Lookup(p.Repo)
	if queue.Recheck && !pinned {
		return none, nil, recheck
	}
	byID := map[string]*Piece{}
	for _, pc := range ready {
		byID[pc.ID] = pc
	}
	base := readManifest(p.ID)
	next := pickBatch(p, queue, byID, base, taken, rules.Batch)
	setPieceWait(p.ID, next.Blocked)
	if next.Stale && !pinned {
		markRecheck(p.ID)
		return none, nil, recheck
	}
	if len(next.Pieces) == 0 && next.Stale {
		return none, nil, outdated
	}
	if len(next.Pieces) == 0 {
		claimed.Text = next.Why
		if next.Held {
			claimed.Code = "held"
		}
		return none, nil, claimed
	}
	if w := gather(next.Pieces); w != nil {
		return none, nil, w
	}
	commit := base["__commit"]
	changed, whole, err := githubClient().ChangedSince(p.Repo, commit, p.Branch)
	if err != nil && ghpr.StatusCode(err) != 404 {
		return none, nil, checkProblem(err)
	}
	moved := err != nil || !whole
	for _, rel := range changed {
		if _, ours := next.Files[rel]; ours && rel != "configure.py" {
			moved = true
		}
	}
	if moved {
		if pinned || p.Pin != "" && commit == p.Pin { // there is no newer checked code to try again on yet
			return none, nil, outdated
		}
		markRecheck(p.ID)
		return none, nil, recheck
	}
	files := map[string]*string{}
	for rel, sha := range next.Files {
		if rel != "configure.py" && !adapterSourceAllowed(p, rel) {
			return none, nil, fmt.Errorf("%s is not a file DecompQuest may send", rel)
		}
		if sha == "" {
			files[rel] = nil
			continue
		}
		data, err := os.ReadFile(ledgerBlob(p.ID, sha))
		if err != nil {
			return none, nil, err
		}
		s := string(data)
		files[rel] = &s
	}
	if len(files) == 0 {
		return none, nil, fmt.Errorf("nothing to hand in")
	}
	var lines []string
	for _, pc := range next.Pieces {
		lines = append(lines, fmt.Sprintf("- `%s` in `%s` (%s)", pc.Pretty, pc.Source, pc.Title))
	}
	c, list := getConfig(), strings.Join(lines, "\n")
	return ghpr.Submission{
		Upstream: p.Repo, BaseBranch: p.Branch, BaseCommit: commit, Files: files,
		Title: pullTitle(rules, next.Pieces, fmt.Sprintf("Match %d function(s) via DecompQuest", len(next.Pieces))),
		Body: fmt.Sprintf(`Matched %d function(s), contributed via [DecompQuest](%s) by **@%s** (AI-assisted, %s).

%s

Checked locally on %s before sending: clean rebuild, each function at 100%% in the objdiff report, no other
function got worse, no inline asm/pragma added, only source files changed. Please run the project's own
gate/CI as usual. Happy to have this closed if it doesn't fit the project.`, len(next.Pieces), projectHome, c.GitHubUser, providerLabel(c), list, commit[:min(len(commit), 10)]),
		Message: fmt.Sprintf("Match %d function(s)\n\n%s\n\nContributed via DecompQuest (AI-assisted).", len(next.Pieces), list),
	}, next.Pieces, nil
}

func setPieceWait(id string, why map[string]string) {
	waitMu.Lock()
	pieceWait[id] = why
	waitMu.Unlock()
}

func markSent(pieces []*Piece, url string, files map[string]*string) {
	withState(func() {
		for _, pc := range pieces {
			pc.Status, pc.PRURL, pc.Note, pc.Updated = "sent", url, "Sent, waiting for the team to review", time.Now()
			pc.SentAt, pc.Review, pc.Settled, pc.Blob = pc.Updated, "", false, ""
			if text := files[pc.Source]; text != nil {
				pc.Blob = gitBlob(*text)
			}
		}
	})
}

// gitBlob is the name git gives a file's content.
func gitBlob(text string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(text), text))))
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

// pullNumber splits https://github.com/owner/repo/pull/N.
func pullNumber(url string) (string, int) {
	parts := strings.Split(strings.TrimPrefix(url, "https://github.com/"), "/")
	if len(parts) < 4 {
		return "", 0
	}
	n, _ := strconv.Atoi(parts[3])
	return parts[0] + "/" + parts[1], n
}

func unsettled(id string) map[string][]*Piece {
	out := map[string][]*Piece{}
	stMu.Lock()
	defer stMu.Unlock()
	for _, pc := range st.Pieces {
		if pc.Project == id && pc.Status == "sent" && !pc.Settled && pc.Branch != "" {
			out[pc.PRURL] = append(out[pc.PRURL], pc)
		}
	}
	return out
}

func hasUnsettled(id string) bool { return len(unsettled(id)) > 0 }

// settle looks again after opening a pull request. If another computer opened one at the same moment and
// there is no room for both, the newer one is closed by its own sender and its pieces wait their turn.
func settle(p Project) error {
	for url, pieces := range unsettled(p.ID) {
		_, number := pullNumber(url)
		var work openWork
		listed := false
		for try := 0; try < 4 && !listed; try++ {
			if try > 0 {
				time.Sleep(settleGap)
			}
			var err error
			if work, err = readOpenWork(p, 0); err != nil {
				return err
			}
			for _, pull := range work.Pulls {
				listed = listed || pull.Number == number
			}
		}
		why, back := work.mustStepBack(number, policyFor(p).MaxOpen)
		if !listed && time.Since(pieces[0].SentAt) < 10*time.Minute {
			return fmt.Errorf("pull request %d is not in GitHub's list yet", number)
		}
		if back && time.Since(pieces[0].SentAt) < settleTime {
			gh := githubClient()
			if err := gh.ClosePull(p.Repo, number); err != nil {
				return err
			}
			left := pieces[0].Branch // removed on the next try if it cannot be now
			for _, pull := range work.Pulls {
				if pull.Number == number && pull.Head.Repo != nil {
					if err := gh.DeleteBranch(pull.Head.Repo.FullName, pull.Head.Ref); err != nil {
						logf("%s: branch could not be removed: %v", p.ID, err)
					} else {
						left = ""
					}
				}
			}
			logf("%s: closed our pull request %d: %s", p.ID, number, why)
			withState(func() {
				for _, pc := range pieces {
					pc.Status, pc.PRURL, pc.Branch, pc.Blob = "ready", "", left, ""
					pc.Note = why + " Yours waits here and is sent later."
				}
			})
			openData.Lock() // the list we hold still shows the pull request we just closed
			delete(openSeen, strings.ToLower(p.Repo))
			openData.Unlock()
			continue
		}
		withState(func() {
			for _, pc := range pieces {
				pc.Settled = true
			}
		})
	}
	return nil
}

// prWatcher keeps the project rules fresh and finds out what became of our pull requests.
func prWatcher() {
	last := time.Now()
	for {
		last = refreshProjectStatus(last)
		time.Sleep(policyRetry)
	}
}

func refreshProjectStatus(lastPRCheck time.Time) time.Time {
	if refreshPolicy() == nil {
		// A cached withdrawal blocks hand-in before it can reread the file.
		// Recheck only files already consulted, keeping the last answer on error.
		for _, p := range allProjects() {
			_ = readTeamFile(registryPolicyFor(p), true)
		}
	}
	if time.Since(lastPRCheck) < 30*time.Minute {
		return lastPRCheck
	}
	if refreshPRs() {
		sendStats()
	}
	return time.Now()
}

// refreshPRs reports whether any piece was accepted or closed.
func refreshPRs() (changed bool) {
	prMu.Lock()
	defer prMu.Unlock()
	stMu.Lock()
	open, closed := map[string][]*Piece{}, map[string][]*Piece{}
	for _, pc := range st.Pieces {
		if pc.PRURL == "" {
			continue
		}
		if pc.Status == "sent" {
			open[pc.PRURL] = append(open[pc.PRURL], pc)
		} else if pc.Status == "declined" && time.Since(pc.ClosedAt) < landedDays*24*time.Hour {
			closed[pc.PRURL] = append(closed[pc.PRURL], pc)
		}
	}
	stMu.Unlock()
	gh := githubClient()
	for url, pieces := range open {
		repo, number := pullNumber(url)
		p, ok := projectByID(pieces[0].Project)
		if number == 0 || !ok {
			continue
		}
		pull, err := gh.GetPull(repo, number)
		if err != nil {
			continue
		}
		if pull.State == "open" && !pull.Merged {
			if asked, err := gh.ChangesRequested(repo, number); err == nil {
				withState(func() {
					for _, pc := range pieces {
						pc.Review, pc.Note = "", "Sent, waiting for the team to review"
						if asked {
							pc.Review, pc.Note = "changes", "The team asked for changes. Open the pull request to see what they need."
						}
					}
				})
			}
			continue
		}
		used := map[*Piece]bool{}
		if !pull.Merged {
			if used, err = landedPieces(gh, p, repo, number, pieces); err != nil {
				continue // ask again next time rather than guess
			}
		}
		withState(func() {
			for _, pc := range pieces {
				pc.Review, pc.Updated = "", time.Now()
				if pull.Merged || used[pc] {
					pc.Status, pc.Note = "accepted", "Accepted by the team"
				} else {
					pc.Status, pc.Note, pc.ClosedAt = "declined", "The team closed it", pc.Updated
				}
			}
		})
		markRecheck(p.ID)
		changed = true
	}
	// Some teams close the pull request first and add the work themselves later.
	for url, pieces := range closed {
		repo, number := pullNumber(url)
		p, ok := projectByID(pieces[0].Project)
		if number == 0 || !ok || time.Since(landedAt[url]) < landedEvery {
			continue
		}
		used, err := landedPieces(gh, p, repo, number, pieces)
		if err != nil {
			continue
		}
		landedAt[url] = time.Now()
		if len(used) > 0 {
			withState(func() {
				for pc := range used {
					pc.Status, pc.Note, pc.Updated = "accepted", "The team closed the pull request and added your work themselves", time.Now()
				}
			})
			changed = true
		}
	}
	return changed
}

func landedPieces(gh *ghpr.Client, p Project, repo string, number int, pieces []*Piece) (map[*Piece]bool, error) {
	out := map[*Piece]bool{}
	for _, pc := range pieces {
		since := pc.SentAt
		if since.IsZero() {
			since = pc.Started
		}
		ok, err := gh.Landed(repo, p.Branch, ghpr.Sent{Path: pc.Source, Blob: pc.Blob, Number: number, Since: since})
		if err != nil {
			return nil, err
		}
		if ok {
			out[pc] = true
		}
	}
	return out, nil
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

	githubLoginBase = "https://github.com"
)

func startDeviceFlow() error {
	if githubClientID == "" {
		return fmt.Errorf("GitHub sign-in isn't configured in this build yet")
	}
	form := url.Values{"client_id": {githubClientID}, "scope": {"public_repo"}}
	req, _ := http.NewRequest("POST", githubLoginBase+"/login/device/code", strings.NewReader(form.Encode()))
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
			rq, _ := http.NewRequest("POST", githubLoginBase+"/login/oauth/access_token", strings.NewReader(f.Encode()))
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
				if u.Login == "" { // without a name the user could not see who the work is sent as
					devMu.Lock()
					dev.Status, dev.Error = "error", "no_account"
					devMu.Unlock()
					return
				}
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

// branchName is new for every pull request. A team can ask for its own first part; then a pull request
// about one file is named after it. The marker in the description identifies ours either way.
func branchName(rules launchEntry, user string, pieces []*Piece) string {
	if rules.BranchPrefix == "" {
		return handInBranch + branchSafe(user) + "-" + randCode(8)
	}
	file := pieces[0].Source
	for _, pc := range pieces {
		if pc.Source != file {
			return rules.BranchPrefix + "decompquest-" + branchSafe(user) + "-" + randCode(8)
		}
	}
	file = strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(file, "src/"), path.Ext(file)), "/", "__")
	return rules.BranchPrefix + strings.Trim(unitBad.ReplaceAllString(file, "-"), "-") + "-" + randCode(6)
}

var unitBad = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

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
