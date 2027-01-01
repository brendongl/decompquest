package main

// The rules each game project sets for DecompQuest work: registry/launch.json. The file is data only.
// It can say who agreed, how much and when to stop. It cannot say where work goes (that must match the
// app's own project list) and it cannot answer for the user: see handin_choice.go.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/sparecycles/sparecycles/internal/teamfile"
	"github.com/sparecycles/sparecycles/registry"
)

const (
	policyEvery   = time.Hour       // how often the rules are read again
	policyRetry   = 5 * time.Minute // after a failed read
	defaultOpen   = 3
	defaultBatch  = 3
	maxOpenCap    = 10 // no rules file can ask for more than this
	maxBatchCap   = 50
	maxPolicyRows = 2000
)

type launchEntry struct {
	ID          string   `json:"id"`
	Repo        string   `json:"repo"`
	Consent     string   `json:"consent"`              // none | agreed
	ConsentURL  string   `json:"consentUrl,omitempty"` // where the maintainer said yes, in public
	MaxOpen     int      `json:"maxOpen"`              // open DecompQuest pull requests, all users together
	Batch       int      `json:"batch"`                // pieces per pull request
	Paused      bool     `json:"paused"`
	PauseReason string   `json:"pauseReason,omitempty"`
	Rules       []string `json:"rules,omitempty"` // extra wishes, shown to the user as plain text
	// ClaimIssue: the team wants an issue opened for every file first. This version cannot do that, so it
	// does not send to such a team; a later one may.
	ClaimIssue   bool     `json:"claimIssue,omitempty"`
	ClaimTitle   string   `json:"claimTitle,omitempty"`   // title of that issue, with {file}
	PullTitle    string   `json:"pullTitle,omitempty"`    // may hold {file} and {count}
	BranchPrefix string   `json:"branchPrefix,omitempty"` // instead of "decompquest/", such as "unit/"
	TargetBranch string   `json:"targetBranch,omitempty"` // the project list's branch already is this one
	DoNotTouch   []string `json:"doNotTouch,omitempty"`   // files no AI is given work in; see teamfile.Blocked
	// ExtraCheck: a command the team wants run first. It is never run. Until a person builds it into the app,
	// nothing is sent to such a team.
	ExtraCheck   string `json:"extraCheck,omitempty"`
	AIConditions string `json:"aiConditions,omitempty"`
	Contact      string `json:"contact,omitempty"`
	ProgressURL  string `json:"progressUrl,omitempty"`

	unreadable bool // this version does not understand the project's line, so nothing is sent there
}

type launchPolicy map[string]launchEntry

func (e launchEntry) agreed() bool { return e.Consent == "agreed" }

// parseLaunchPolicy accepts each project's line whole or not at all. A line this version does not understand,
// from a mistake or from a newer version, stops sending to that project and to no other.
func parseLaunchPolicy(b []byte) (launchPolicy, error) {
	var in struct {
		Schema   int               `json:"schema"`
		Projects []json.RawMessage `json:"projects"`
	}
	if err := strictJSON(b, &in); err != nil {
		return nil, err
	}
	if in.Schema != 1 {
		return nil, fmt.Errorf("unknown rules version %d", in.Schema)
	}
	if len(in.Projects) == 0 || len(in.Projects) > maxPolicyRows {
		return nil, errors.New("no usable project rules")
	}
	out := launchPolicy{}
	for _, raw := range in.Projects {
		e := launchEntry{MaxOpen: defaultOpen, Batch: defaultBatch}
		err := strictJSON(raw, &e)
		if err == nil {
			err = e.check()
		}
		if err != nil {
			var who struct{ ID, Repo string }
			_ = json.Unmarshal(raw, &who)
			logf("rules for %.60q: %v", who.ID, err)
			e = launchEntry{ID: who.ID, Repo: who.Repo, Consent: "none", unreadable: true}
		}
		if _, twice := out[e.ID]; twice {
			e = launchEntry{ID: e.ID, Repo: e.Repo, Consent: "none", unreadable: true}
		}
		out[e.ID] = e
	}
	return out, nil
}

func strictJSON(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("unexpected text after the rules")
	}
	return nil
}

func (e launchEntry) check() error {
	if !safeID.MatchString(e.ID) || !safeRepo.MatchString(e.Repo) || strings.Contains(e.Repo, "..") {
		return errors.New("unsafe id or repository")
	}
	switch e.Consent {
	case "none":
		if e.ConsentURL != "" {
			return errors.New("a link needs consent \"agreed\"")
		}
	case "agreed":
		// Only the project's own pages count as the place where its maintainer agreed.
		u, err := url.Parse(e.ConsentURL)
		if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil ||
			!strings.HasPrefix(strings.ToLower(u.Path), "/"+strings.ToLower(e.Repo)+"/") || strings.Contains(u.Path, "..") {
			return errors.New("agreement needs a link to the project's own GitHub pages")
		}
	default:
		return errors.New("consent must be \"none\" or \"agreed\"")
	}
	if e.MaxOpen < 0 || e.MaxOpen > maxOpenCap || e.Batch < 1 || e.Batch > maxBatchCap {
		return errors.New("limits are out of range")
	}
	if e.BranchPrefix != "" && !teamfile.GoodPrefix(e.BranchPrefix) {
		return errors.New("branchPrefix must be one short lowercase word and a slash")
	}
	if e.TargetBranch != "" && !teamfile.GoodBranch(e.TargetBranch) {
		return errors.New("targetBranch is not a usable name")
	}
	if e.ClaimTitle != "" && !teamfile.GoodTitle(e.ClaimTitle, true) || !teamfile.GoodTitle(e.PullTitle, false) {
		return errors.New("a title is too long or has an unknown {word}")
	}
	if len(e.DoNotTouch) > 30 {
		return errors.New("too many protected files")
	}
	for _, p := range e.DoNotTouch {
		if !teamfile.GoodPath(p) {
			return errors.New("unsafe protected file")
		}
	}
	if len(e.Rules) > 10 || !plainText(e.PauseReason, 200) || !plainText(e.ExtraCheck, 200) || !plainText(e.AIConditions, 200) ||
		!plainText(e.Contact, 40) || !plainText(e.ProgressURL, 200) {
		return errors.New("text is too long or unreadable")
	}
	for _, r := range e.Rules {
		if r == "" || !plainText(r, 200) {
			return errors.New("text is too long or unreadable")
		}
	}
	return nil
}

func plainText(s string, n int) bool {
	return len(s) <= n && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

var (
	polMu     sync.Mutex
	polFetch  sync.Mutex // one read at a time
	pol       launchPolicy
	polSeen   time.Time // last time the repository's rules were read and valid, since this start
	polTried  time.Time
	launchURL = func() string { return regexp.MustCompile(`[^/]*$`).ReplaceAllString(registryURL, "launch.json") }
)

func launchPolicyPath() string { return filepath.Join(dataDir, "launch.json") }

// Return the registry entry and its observation time from the same snapshot.
func registryPolicyFor(p Project) (launchEntry, time.Time) {
	polMu.Lock()
	defer polMu.Unlock()
	if pol == nil {
		if b, err := os.ReadFile(launchPolicyPath()); err == nil {
			pol, _ = parseLaunchPolicy(b)
		}
		if pol == nil {
			pol, _ = parseLaunchPolicy(registry.Launch)
		}
		if pol == nil {
			pol = launchPolicy{}
		}
	}
	e, ok := pol[p.ID]
	if !ok || !strings.EqualFold(e.Repo, p.Repo) {
		e = launchEntry{ID: p.ID, Repo: p.Repo, Consent: "none", MaxOpen: defaultOpen, Batch: defaultBatch}
	}
	return e, polSeen
}

// policyFor gives the rules for p. A project without rules, or rules written for another repository,
// has not agreed to anything.
func policyFor(p Project) launchEntry {
	e, seen := registryPolicyFor(p)
	return withTeamFile(e, seen, false)
}

// Promotion follows the latest observation. Hand-in still applies the team's
// own restrictions and checks the original file before sending.
func partnerURL(p Project) string {
	e, seen := registryPolicyFor(p)
	if rules := withTeamFile(e, seen, true); rules.agreed() && !rules.Paused {
		return rules.ConsentURL
	}
	return ""
}

// refreshPolicy makes sure the rules were read within the last hour. Sending waits when it fails:
// a pause or a withdrawn agreement must never be missed because this computer was offline.
func refreshPolicy() error {
	polFetch.Lock()
	defer polFetch.Unlock()
	polMu.Lock()
	seen, tried := polSeen, polTried
	polMu.Unlock()
	if time.Since(seen) < policyEvery {
		return nil
	}
	if time.Since(tried) < policyRetry {
		return errors.New("the project rules could not be read a moment ago")
	}
	b, err := fetchURL(launchURL())
	var next launchPolicy
	if err == nil {
		next, err = parseLaunchPolicy(b)
	}
	polMu.Lock()
	defer polMu.Unlock()
	polTried = time.Now()
	if err != nil {
		logf("project rules: %v", err)
		return err
	}
	pol, polSeen = next, polTried
	if err := writeFileAtomic(launchPolicyPath(), b); err != nil {
		logf("project rules could not be saved: %v", err)
	}
	return nil
}
