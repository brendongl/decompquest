package main

// decompquest.json in a project's own repository is where its team agreed. The rules file on our main branch is a
// copy that can be hours old, so the app reads the original again before it sends anything. A deleted file, a pause
// or a lower limit counts at once, without waiting for us. See docs/team-file.md.

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/teamfile"
)

type teamAnswer struct {
	at   time.Time
	file *teamfile.File // nil: no file any more, or one that says nothing usable
}

var (
	teamMu      sync.Mutex
	teamFetch   sync.Mutex                // serialize watcher and hand-in reads without blocking policyFor
	teamSeen    = map[string]teamAnswer{} // by consentUrl
	teamRawBase = "https://raw.githubusercontent.com"
)

// teamFileBranch: the branch in consentUrl when the agreement is the team's own file, else "".
func teamFileBranch(e launchEntry) string {
	rest, ok := strings.CutPrefix(strings.ToLower(e.ConsentURL), "https://github.com/"+strings.ToLower(e.Repo)+"/blob/")
	if !ok || !strings.HasSuffix(rest, "/"+teamfile.Name) {
		return ""
	}
	branch := e.ConsentURL[len(e.ConsentURL)-len(rest) : len(e.ConsentURL)-len(teamfile.Name)-1]
	if !teamfile.GoodBranch(branch) {
		return ""
	}
	return branch
}

// A pause in either source holds until that source clears it.
func withTeamFile(e launchEntry) launchEntry {
	if !e.agreed() || teamFileBranch(e) == "" {
		return e
	}
	teamMu.Lock()
	seen, ok := teamSeen[e.ConsentURL]
	teamMu.Unlock()
	if !ok {
		return e
	}
	f := seen.file
	if f == nil || !f.AcceptsAI {
		return launchEntry{ID: e.ID, Repo: e.Repo, Consent: "none", MaxOpen: 0, Batch: 1}
	}
	target := e.TargetBranch
	e.MaxOpen, e.Batch, e.Rules = *f.MaxOpen, *f.Batch, f.Rules
	if !e.Paused {
		e.Paused, e.PauseReason = f.Paused, f.PauseReason
	}
	e.ClaimIssue, e.ClaimTitle, e.PullTitle, e.BranchPrefix = f.Claim == "issue", f.ClaimTitle, f.PullTitle, f.BranchPrefix
	e.DoNotTouch, e.ExtraCheck, e.AIConditions, e.Contact, e.TargetBranch = f.DoNotTouch, f.ExtraCheck, f.AIConditions, f.Contact, f.TargetBranch
	if e.TargetBranch != target && !e.Paused { // the code here is still from the other branch
		e.Paused, e.PauseReason = true, "it moved to another branch, which we are checking"
	}
	return e
}

// refreshTeamFile makes sure the team's own file was read within the last hour. Sending waits when it fails.
func refreshTeamFile(p Project) error {
	return readTeamFile(registryPolicyFor(p), false)
}

func readTeamFile(e launchEntry, cachedOnly bool) error {
	branch := teamFileBranch(e)
	if !e.agreed() || branch == "" {
		return nil // agreed in another way: the copy is all there is
	}
	teamFetch.Lock()
	defer teamFetch.Unlock()
	teamMu.Lock()
	seen, ok := teamSeen[e.ConsentURL]
	teamMu.Unlock()
	if cachedOnly && !ok || time.Since(seen.at) < policyEvery {
		return nil
	}
	parts := strings.Split(branch, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	c := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest("GET", teamRawBase+"/"+e.Repo+"/"+strings.Join(parts, "/")+"/"+teamfile.Name, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "DecompQuest")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	next := teamAnswer{at: time.Now()}
	switch resp.StatusCode {
	case http.StatusNotFound:
	case http.StatusOK:
		b, err := io.ReadAll(io.LimitReader(resp.Body, teamfile.MaxBytes+1))
		if err != nil {
			return err
		}
		if f, err := teamfile.Parse(b, e.Repo); err == nil {
			next.file = &f
		} else {
			logf("%s: %s cannot be used: %v", e.ID, teamfile.Name, err)
		}
	default:
		return errors.New("GitHub answered " + resp.Status)
	}
	teamMu.Lock()
	teamSeen[e.ConsentURL] = next
	teamMu.Unlock()
	return nil
}

// refreshRules reads both: our list and the team's own file.
func refreshRules(p Project) error {
	if err := refreshPolicy(); err != nil {
		return err
	}
	return refreshTeamFile(p)
}

// asks is what the user sees before sending.
func (e launchEntry) asks() []string {
	if e.AIConditions == "" {
		return e.Rules
	}
	return append([]string{e.AIConditions}, e.Rules...)
}

// offLimits: the team does not want AI work in this file.
func offLimits(p Project, rel string) bool { return teamfile.Blocked(policyFor(p).DoNotTouch, rel) }

// pullTitle fills in the team's own pattern, or ours.
func pullTitle(rules launchEntry, pieces []*Piece, ours string) string {
	if rules.PullTitle == "" || len(pieces) == 0 {
		return ours
	}
	return strings.NewReplacer("{file}", pieces[0].Source, "{count}", strconv.Itoa(len(pieces))).Replace(rules.PullTitle)
}
