// Package teamfile reads decompquest.json, the file a game project keeps in its own repository to say that it
// accepts DecompQuest work and on what terms. Only people who can change the repository can add it, so the file
// is the team's agreement. Everything in it is data: nothing here is ever run. See docs/team-file.md.
package teamfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"
)

const (
	Name     = "decompquest.json" // in the top folder of the default branch
	MaxBytes = 32 << 10
	MaxOpen  = 10
	MaxBatch = 50
)

type File struct {
	SchemaURL    string   `json:"$schema,omitempty"`
	Schema       int      `json:"schema"`
	Repo         string   `json:"repo"`
	AcceptsAI    bool     `json:"acceptsAI"`
	AIConditions string   `json:"aiConditions,omitempty"`
	NoGameFiles  bool     `json:"noGameFiles"`
	Contact      string   `json:"contact"`
	Paused       bool     `json:"paused,omitempty"`
	PauseReason  string   `json:"pauseReason,omitempty"`
	MaxOpen      *int     `json:"maxOpen,omitempty"` // default 3
	Batch        *int     `json:"batch,omitempty"`   // default 3
	Version      string   `json:"version,omitempty"`
	Claim        string   `json:"claim,omitempty"` // "none" (default) or "issue"
	ClaimTitle   string   `json:"claimTitle,omitempty"`
	PullTitle    string   `json:"pullTitle,omitempty"`
	BranchPrefix string   `json:"branchPrefix,omitempty"`
	TargetBranch string   `json:"targetBranch,omitempty"`
	DoNotTouch   []string `json:"doNotTouch,omitempty"`
	ExtraCheck   string   `json:"extraCheck,omitempty"`
	Rules        []string `json:"rules,omitempty"`
	ProgressURL  string   `json:"progressUrl,omitempty"`
}

var (
	RepoRe    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9_.-]{1,100}$`)
	loginRe   = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	prefixRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}/$`)
	branchRe  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]{0,99}$`)
	versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)
	pathRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.*+/ -]{0,119}$`)
)

// GoodRepo accepts owner/name as GitHub writes it, and nothing that could mean another address.
func GoodRepo(s string) bool {
	_, name, _ := strings.Cut(s, "/")
	return RepoRe.MatchString(s) && name != "." && name != ".." && !strings.HasSuffix(strings.ToLower(name), ".git")
}

// GoodBranch accepts ordinary branch names only.
func GoodBranch(s string) bool {
	return branchRe.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//") &&
		!strings.HasSuffix(s, "/") && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, ".lock")
}

// GoodPrefix accepts one short lowercase word and a slash, such as "unit/".
func GoodPrefix(s string) bool { return prefixRe.MatchString(s) }

// GoodPath accepts a file, a folder ending in "/", or a pattern with "*".
func GoodPath(s string) bool {
	return pathRe.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//")
}

// Plain says whether s is printable text of at most n bytes. Pages still have to escape it.
func Plain(s string, n int) bool {
	return len(s) <= n && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// GoodTitle: a title pattern may use {file} and {count}, nothing else in braces.
func GoodTitle(s string, needFile bool) bool {
	rest := strings.NewReplacer("{file}", "", "{count}", "").Replace(s)
	return Plain(s, 120) && !strings.ContainsAny(rest, "{}") && (!needFile || strings.Contains(s, "{file}"))
}

// Parse accepts the file whole or not at all. repo is where the file was found: a copy or a fork carries
// somebody else's file, and that file is no agreement. The error is written for the project's team.
func Parse(b []byte, repo string) (File, error) {
	var f File
	if len(b) > MaxBytes {
		return f, errors.New("the file is too long")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return File{}, fmt.Errorf("it has an entry we do not know: %.60s", name)
		}
		return File{}, errors.New("it is not valid JSON, or an entry has the wrong kind of value")
	}
	if _, err := d.Token(); err != io.EOF {
		return File{}, errors.New("there is extra text after the end")
	}
	if err := f.check(repo); err != nil {
		return File{}, err
	}
	return f, nil
}

func (f *File) check(repo string) error {
	three := func(p **int) {
		if *p == nil {
			n := 3
			*p = &n
		}
	}
	three(&f.MaxOpen)
	three(&f.Batch)
	if f.Claim == "" {
		f.Claim = "none"
	}
	if f.Claim == "issue" && f.ClaimTitle == "" {
		f.ClaimTitle = "claim: {file}"
	}
	texts := map[string]string{"aiConditions": f.AIConditions, "pauseReason": f.PauseReason, "extraCheck": f.ExtraCheck}
	switch {
	case f.Schema != 1:
		return errors.New("\"schema\" must be 1")
	case !GoodRepo(f.Repo):
		return errors.New("\"repo\" must be owner/name")
	case !strings.EqualFold(f.Repo, repo):
		return fmt.Errorf("it was written for %s, not for %s", f.Repo, repo)
	case !f.NoGameFiles:
		return errors.New("\"noGameFiles\" must be true: we only list projects without game files")
	case !loginRe.MatchString(f.Contact):
		return errors.New("\"contact\" must be a GitHub account name")
	case *f.MaxOpen < 0 || *f.MaxOpen > MaxOpen:
		return fmt.Errorf("\"maxOpen\" must be from 0 to %d", MaxOpen)
	case *f.Batch < 1 || *f.Batch > MaxBatch:
		return fmt.Errorf("\"batch\" must be from 1 to %d", MaxBatch)
	case f.Version != "" && !versionRe.MatchString(f.Version):
		return errors.New("\"version\" is not a folder name in config/")
	case f.Claim != "none" && f.Claim != "issue":
		return errors.New("\"claim\" must be \"none\" or \"issue\"")
	case f.Claim == "none" && f.ClaimTitle != "":
		return errors.New("\"claimTitle\" only works with \"claim\": \"issue\"")
	case f.ClaimTitle != "" && !GoodTitle(f.ClaimTitle, true):
		return errors.New("\"claimTitle\" must be short and contain {file}")
	case !GoodTitle(f.PullTitle, false):
		return errors.New("\"pullTitle\" must be short; it can use {file} and {count}")
	case f.BranchPrefix != "" && !GoodPrefix(f.BranchPrefix):
		return errors.New("\"branchPrefix\" must be one short lowercase word and a slash, such as \"unit/\"")
	case f.TargetBranch != "" && !GoodBranch(f.TargetBranch):
		return errors.New("\"targetBranch\" is not a usable branch name")
	case len(f.DoNotTouch) > 30:
		return errors.New("\"doNotTouch\" can hold 30 entries")
	case len(f.Rules) > 10:
		return errors.New("\"rules\" can hold 10 entries")
	case f.ProgressURL != "" && !goodURL(f.ProgressURL):
		return errors.New("\"progressUrl\" must be an https address")
	}
	for name, s := range texts {
		if !Plain(s, 200) {
			return fmt.Errorf("%q must be one line of at most 200 characters", name)
		}
	}
	for _, p := range f.DoNotTouch {
		if !GoodPath(p) {
			return errors.New("\"doNotTouch\" entries must be paths inside the repository, such as \"src/dolphin/\"")
		}
	}
	for _, r := range f.Rules {
		if r == "" || !Plain(r, 200) {
			return errors.New("each of \"rules\" must be one line of at most 200 characters")
		}
	}
	return nil
}

func goodURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= 200 && u.Scheme == "https" && u.Host != "" && u.User == nil && Plain(s, 200)
}

// URL is the public page of a project's file, the record that its team agreed.
func URL(repo, branch string) string {
	return "https://github.com/" + repo + "/blob/" + branch + "/" + Name
}

// Blocked says whether a team wants AI work to stay away from file. A pattern names a file, a folder and
// everything in it, or uses "*" inside one folder name or file name. Letter case is ignored: too careful is fine.
func Blocked(patterns []string, file string) bool {
	parts := strings.Split(strings.ToLower(path.Clean(strings.ReplaceAll(file, `\`, "/"))), "/")
	for _, p := range patterns {
		want := strings.Split(strings.Trim(strings.ToLower(p), "/"), "/")
		if want[len(want)-1] == "**" {
			want = want[:len(want)-1]
		}
		if len(want) > len(parts) {
			continue
		}
		hit := true
		for i := range want {
			if ok, err := path.Match(want[i], parts[i]); err != nil || !ok {
				hit = false
				break
			}
		}
		if hit {
			return true
		}
	}
	return false
}
