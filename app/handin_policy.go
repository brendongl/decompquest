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
	ClaimIssue   bool   `json:"claimIssue,omitempty"`
	BranchPrefix string `json:"branchPrefix,omitempty"` // instead of "decompquest/", such as "unit/"
}

type launchPolicy map[string]launchEntry

func (e launchEntry) agreed() bool { return e.Consent == "agreed" }

// parseLaunchPolicy accepts the file whole or not at all.
func parseLaunchPolicy(b []byte) (launchPolicy, error) {
	var in struct {
		Schema   int `json:"schema"`
		Projects []struct {
			ID          string   `json:"id"`
			Repo        string   `json:"repo"`
			Consent     string   `json:"consent"`
			ConsentURL  string   `json:"consentUrl"`
			MaxOpen     *int     `json:"maxOpen"`
			Batch       *int     `json:"batch"`
			Paused      bool     `json:"paused"`
			PauseReason string   `json:"pauseReason"`
			Rules       []string `json:"rules"`
			ClaimIssue  bool     `json:"claimIssue"`
			BranchStart string   `json:"branchPrefix"`
		} `json:"projects"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("unexpected text after the rules")
	}
	if in.Schema != 1 {
		return nil, fmt.Errorf("unknown rules version %d", in.Schema)
	}
	if len(in.Projects) == 0 || len(in.Projects) > maxPolicyRows {
		return nil, errors.New("no usable project rules")
	}
	out := launchPolicy{}
	for _, p := range in.Projects {
		e := launchEntry{ID: p.ID, Repo: p.Repo, Consent: p.Consent, ConsentURL: p.ConsentURL, MaxOpen: defaultOpen, Batch: defaultBatch,
			Paused: p.Paused, PauseReason: p.PauseReason, Rules: p.Rules, ClaimIssue: p.ClaimIssue, BranchPrefix: p.BranchStart}
		if p.MaxOpen != nil {
			e.MaxOpen = *p.MaxOpen
		}
		if p.Batch != nil {
			e.Batch = *p.Batch
		}
		if err := e.check(); err != nil {
			return nil, fmt.Errorf("rules for %q: %w", p.ID, err)
		}
		if _, twice := out[e.ID]; twice {
			return nil, fmt.Errorf("rules for %q appear twice", e.ID)
		}
		out[e.ID] = e
	}
	return out, nil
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
	if e.BranchPrefix != "" && !safePrefix.MatchString(e.BranchPrefix) {
		return errors.New("branchPrefix must be one short lowercase word and a slash")
	}
	if len(e.Rules) > 10 || !plainText(e.PauseReason, 200) {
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

var safePrefix = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}/$`)

var (
	polMu     sync.Mutex
	polFetch  sync.Mutex // one read at a time
	pol       launchPolicy
	polSeen   time.Time // last time the repository's rules were read and valid, since this start
	polTried  time.Time
	launchURL = func() string { return regexp.MustCompile(`[^/]*$`).ReplaceAllString(registryURL, "launch.json") }
)

func launchPolicyPath() string { return filepath.Join(dataDir, "launch.json") }

// currentPolicy returns the newest valid rules this computer has: read, saved or built in.
func currentPolicy() launchPolicy {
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
	return pol
}

// policyFor gives the rules for p. A project without rules, or rules written for another repository,
// has not agreed to anything.
func policyFor(p Project) launchEntry {
	e, ok := currentPolicy()[p.ID]
	if !ok || !strings.EqualFold(e.Repo, p.Repo) {
		return launchEntry{ID: p.ID, Repo: p.Repo, Consent: "none", MaxOpen: defaultOpen, Batch: defaultBatch}
	}
	return e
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
