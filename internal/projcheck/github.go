package projcheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sparecycles/sparecycles/internal/teamfile"
)

// GitHub reads public repositories. It can reach three fixed places only: whatever a visitor or a repository
// says, no other address is ever opened. It never writes.
type GitHub struct {
	API, Raw, Progress string // set by NewGitHub; tests replace them
	Token              string // optional, sent to API only
	HTTP               *http.Client
	Pause              time.Duration // before a second try
	MaxTree            int64         // longest file list to read, in bytes
}

var (
	ErrNotFound = errors.New("not found")
	ErrTooBig   = errors.New("too big")
)

// LimitError: GitHub's own request limit is used up.
type LimitError struct{ Until time.Time }

func (e *LimitError) Error() string { return "GitHub's request limit is used up" }

func NewGitHub(token string) *GitHub {
	g := &GitHub{API: "https://api.github.com", Raw: "https://raw.githubusercontent.com", Progress: "https://decomp.dev", Token: token, Pause: 2 * time.Second, MaxTree: 24 << 20}
	g.HTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		// GitHub answers a renamed repository with a redirect on the same host.
		if len(via) > 3 || next.URL.Host != via[0].URL.Host || next.URL.Scheme != via[0].URL.Scheme {
			return errors.New("redirect to another place")
		}
		return nil
	}}
	return g
}

func (g *GitHub) get(u, accept string, max int64) ([]byte, error) {
	b, err := g.once(u, accept, max)
	var passing busyError
	if errors.As(err, &passing) { // GitHub now and then needs a second request for a long file list
		time.Sleep(g.Pause)
		b, err = g.once(u, accept, max)
	}
	return b, err
}

type busyError int

func (e busyError) Error() string { return fmt.Sprintf("GitHub answered %d", int(e)) }

func (g *GitHub) once(u, accept string, max int64) ([]byte, error) {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "DecompQuest")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if g.Token != "" && strings.HasPrefix(u, g.API+"/") {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return nil, errors.New("GitHub could not be reached")
	}
	defer resp.Body.Close()
	h := resp.Header
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusUnavailableForLegalReasons:
		return nil, ErrNotFound
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden && (h.Get("X-RateLimit-Remaining") == "0" || h.Get("Retry-After") != ""):
		until := time.Now().Add(10 * time.Minute)
		if s, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && h.Get("X-RateLimit-Remaining") == "0" {
			until = time.Unix(s, 0)
		} else if s, err := strconv.Atoi(h.Get("Retry-After")); err == nil && s > 0 {
			until = time.Now().Add(time.Duration(s) * time.Second)
		}
		if most := time.Now().Add(time.Hour + time.Minute); until.After(most) {
			until = most
		}
		return nil, &LimitError{until}
	case resp.StatusCode >= 500:
		return nil, busyError(resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, errors.New("GitHub's answer was cut off")
	}
	if int64(len(b)) > max {
		return nil, ErrTooBig
	}
	return b, nil
}

func (g *GitHub) api(path string, max int64, v any) error {
	b, err := g.get(g.API+"/"+path, "application/vnd.github+json", max)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, v) != nil {
		return errors.New("GitHub's answer could not be read")
	}
	return nil
}

// Repo reads one repository's own record. After a rename the answer carries the new name.
func (g *GitHub) Repo(name string) (Repo, error) {
	var r Repo
	if !teamfile.GoodRepo(name) {
		return r, ErrNotFound
	}
	if err := g.api("repos/"+name, 1<<20, &r); err != nil {
		return r, err
	}
	if r.Private || !teamfile.GoodRepo(r.FullName) || r.ID == 0 {
		return r, ErrNotFound
	}
	return r, nil
}

// Head is the newest commit of a branch.
func (g *GitHub) Head(repo, branch string) (string, error) {
	b, err := g.get(g.API+"/repos/"+repo+"/commits/"+url.PathEscape(branch), "application/vnd.github.sha", 100)
	if err != nil {
		return "", err
	}
	if sha := strings.TrimSpace(string(b)); isSHA(sha) {
		return sha, nil
	}
	return "", errors.New("GitHub's answer could not be read")
}

// Ahead says whether head came after base in the project's history.
func (g *GitHub) Ahead(repo, base, head string) (bool, error) {
	var cmp struct {
		Status string `json:"status"`
	}
	err := g.api("repos/"+repo+"/compare/"+url.PathEscape(base)+"..."+url.PathEscape(head)+"?per_page=1", 8<<20, &cmp)
	if errors.Is(err, ErrNotFound) { // one of them is gone
		return false, nil
	}
	return cmp.Status == "ahead", err
}

func isSHA(s string) bool {
	return len(s) == 40 && strings.Trim(s, "0123456789abcdef") == ""
}

type TreeFile struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"` // blob, tree or commit (a repository inside the repository)
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

type Tree struct {
	Files     []TreeFile `json:"tree"`
	Truncated bool       `json:"truncated"`
}

// Tree lists every file of one exact commit, without opening any.
func (g *GitHub) Tree(repo, commit string) (Tree, error) {
	var t Tree
	err := g.api("repos/"+repo+"/git/trees/"+commit+"?recursive=1", g.MaxTree, &t)
	if errors.Is(err, ErrTooBig) {
		return Tree{Truncated: true}, nil
	}
	return t, err
}

// File reads one file of one exact commit. It does not count against GitHub's request limit.
func (g *GitHub) File(repo, commit, path string, max int64) ([]byte, error) {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if p == "" || p == "." || p == ".." {
			return nil, ErrNotFound
		}
		parts[i] = url.PathEscape(p)
	}
	return g.get(g.Raw+"/"+repo+"/"+url.PathEscape(commit)+"/"+strings.Join(parts, "/"), "", max)
}
