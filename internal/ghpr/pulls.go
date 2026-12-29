package ghpr

// Reading a project's pull requests: which are open, what they touch, and what became of ours.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxAnswer   = 32 << 20
	cacheLimit  = 1500
	maxPullPage = 10 // 1,000 open pull requests
	maxFilePage = 30 // GitHub lists at most 3,000 files
)

type cached struct {
	ETag string          `json:"etag"`
	Body json.RawMessage `json:"body"`
	At   time.Time       `json:"at"`
}

// Cache remembers GitHub's answers and their ETags. It holds public project data only.
type Cache struct {
	Path string // optional file, so a restart does not ask for everything again
	mu   sync.Mutex
	data map[string]cached
}

func (c *Cache) load() {
	if c.data != nil {
		return
	}
	c.data = map[string]cached{}
	if b, err := os.ReadFile(c.Path); err == nil {
		_ = json.Unmarshal(b, &c.data)
	}
	if c.data == nil {
		c.data = map[string]cached{}
	}
}

func (c *Cache) get(key string) cached {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load()
	return c.data[key]
}

func (c *Cache) put(key string, v cached) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load()
	c.data[key] = v
	if len(c.data) > cacheLimit {
		keys := make([]string, 0, len(c.data))
		for k := range c.data {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return c.data[keys[i]].At.Before(c.data[keys[j]].At) })
		for _, k := range keys[:len(keys)-cacheLimit*3/4] {
			delete(c.data, k)
		}
	}
	if c.Path == "" {
		return
	}
	if b, err := json.Marshal(c.data); err == nil && os.WriteFile(c.Path+".tmp", b, 0o600) == nil {
		_ = os.Rename(c.Path+".tmp", c.Path)
	}
}

// Pull is an open pull request.
type Pull struct {
	Number int    `json:"number"`
	URL    string `json:"html_url"`
	Body   string `json:"body"`
	State  string `json:"state"`
	Merged bool   `json:"merged"`
	User   login  `json:"user"`
	Head   ref    `json:"head"`
}

type login struct {
	Login string `json:"login"`
}

type ref struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo *struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}

// OpenPulls lists every open pull request of repo. It never returns a partial list.
func (c *Client) OpenPulls(repo string) ([]Pull, error) {
	var all []Pull
	for page := 1; page <= maxPullPage; page++ {
		var got []Pull
		if err := c.do("GET", fmt.Sprintf("repos/%s/pulls?state=open&per_page=100&page=%d", repo, page), nil, &got); err != nil {
			return nil, err
		}
		all = append(all, got...)
		if len(got) < 100 {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s has too many open pull requests to check", repo)
}

// Issue is an open issue; GitHub lists pull requests here too.
type Issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	User   login  `json:"user"`
}

// OpenIssues lists every open issue of repo. It never returns a partial list.
func (c *Client) OpenIssues(repo string) ([]Issue, error) {
	var all []Issue
	for page := 1; page <= maxPullPage; page++ {
		var got []Issue
		err := c.do("GET", fmt.Sprintf("repos/%s/issues?state=open&per_page=100&page=%d", repo, page), nil, &got)
		if StatusCode(err) == 410 { // the project has issues switched off
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		all = append(all, got...)
		if len(got) < 100 {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s has too many open issues to check", repo)
}

// PullFiles lists the files a pull request touches. The answer cannot change while its newest
// commit stays the same, so it is asked for once per commit.
func (c *Client) PullFiles(repo string, p Pull) ([]string, error) {
	key := fmt.Sprintf("files:%s#%d@%s", strings.ToLower(repo), p.Number, p.Head.SHA)
	var names []string
	if c.Cache != nil && p.Head.SHA != "" {
		if saved := c.Cache.get(key); saved.Body != nil && json.Unmarshal(saved.Body, &names) == nil {
			return names, nil
		}
	}
	for page := 1; page <= maxFilePage; page++ {
		var files []struct {
			Name     string `json:"filename"`
			Previous string `json:"previous_filename"`
		}
		if err := c.do("GET", fmt.Sprintf("repos/%s/pulls/%d/files?per_page=100&page=%d", repo, p.Number, page), nil, &files); err != nil {
			return nil, err
		}
		for _, f := range files {
			names = append(names, f.Name)
			if f.Previous != "" {
				names = append(names, f.Previous)
			}
		}
		if len(files) < 100 {
			break
		}
	}
	if c.Cache != nil && p.Head.SHA != "" {
		b, _ := json.Marshal(names)
		c.Cache.put(key, cached{Body: b, At: time.Now()})
	}
	return names, nil
}

// GetPull reads one pull request.
func (c *Client) GetPull(repo string, number int) (Pull, error) {
	var p Pull
	err := c.do("GET", fmt.Sprintf("repos/%s/pulls/%d", repo, number), nil, &p)
	return p, err
}

// ChangesRequested reports whether a reviewer's latest word is "changes requested".
func (c *Client) ChangesRequested(repo string, number int) (bool, error) {
	var reviews []struct {
		State string `json:"state"`
		User  login  `json:"user"`
	}
	if err := c.do("GET", fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", repo, number), nil, &reviews); err != nil {
		return false, err
	}
	latest := map[string]string{}
	for _, r := range reviews {
		if r.State == "APPROVED" || r.State == "CHANGES_REQUESTED" || r.State == "DISMISSED" {
			latest[r.User.Login] = r.State
		}
	}
	for _, s := range latest {
		if s == "CHANGES_REQUESTED" {
			return true, nil
		}
	}
	return false, nil
}

// ClosePull closes one of our own pull requests.
func (c *Client) ClosePull(repo string, number int) error {
	return c.do("PATCH", fmt.Sprintf("repos/%s/pulls/%d", repo, number), map[string]any{"state": "closed"}, nil)
}

// DeleteBranch removes a branch from the user's fork.
func (c *Client) DeleteBranch(fork, branch string) error {
	return c.do("DELETE", "repos/"+fork+"/git/refs/heads/"+branch, nil, nil)
}

// ChangedSince lists files the branch changed after commit. ok is false when GitHub's list is cut short.
func (c *Client) ChangedSince(repo, commit, branch string) (files []string, ok bool, err error) {
	var cmp struct {
		Files []struct {
			Name     string `json:"filename"`
			Previous string `json:"previous_filename"`
		} `json:"files"`
	}
	if err := c.do("GET", "repos/"+repo+"/compare/"+url.PathEscape(commit)+"..."+url.PathEscape(branch), nil, &cmp); err != nil {
		return nil, false, err
	}
	for _, f := range cmp.Files {
		files = append(files, f.Name)
		if f.Previous != "" {
			files = append(files, f.Previous)
		}
	}
	return files, len(cmp.Files) < 300, nil
}

// Relation says how head stands to base in the project's history: "ahead", "behind", "identical" or "diverged".
// It is "unknown" when GitHub no longer has one of them.
func (c *Client) Relation(repo, base, head string) (string, error) {
	var cmp struct {
		Status string `json:"status"`
	}
	err := c.do("GET", "repos/"+repo+"/compare/"+url.PathEscape(base)+"..."+url.PathEscape(head), nil, &cmp)
	if StatusCode(err) == 404 {
		return "unknown", nil
	}
	return cmp.Status, err
}

// Sent describes one file we handed in, to find out later whether the project kept it.
type Sent struct {
	Path   string
	Blob   string // git object name of the content we sent
	Number int    // our pull request
	Since  time.Time
}

// Landed reports whether a closed pull request's work reached the branch anyway: the project has a
// later commit on the same file that names the pull request, or that holds exactly what we sent.
func (c *Client) Landed(repo, branch string, s Sent) (bool, error) {
	var commits []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	path := "repos/" + repo + "/commits?per_page=30&sha=" + url.QueryEscape(branch) + "&path=" + url.QueryEscape(s.Path) +
		"&since=" + s.Since.Add(-time.Hour).UTC().Format(time.RFC3339)
	if err := c.do("GET", path, nil, &commits); err != nil {
		return false, err
	}
	names := regexp.MustCompile(fmt.Sprintf(`(?:#|/pull/)%d\b`, s.Number))
	for _, x := range commits {
		if names.MatchString(x.Commit.Message) && !strings.HasPrefix(strings.ToLower(x.Commit.Message), "revert") {
			return true, nil
		}
	}
	if s.Blob == "" {
		return false, nil
	}
	for i, x := range commits {
		if i == 10 {
			break
		}
		var f struct {
			SHA string `json:"sha"`
		}
		err := c.do("GET", "repos/"+repo+"/contents/"+(&url.URL{Path: s.Path}).EscapedPath()+"?ref="+x.SHA, nil, &f)
		if StatusCode(err) == 404 {
			continue
		}
		if err != nil {
			return false, err
		}
		if f.SHA == s.Blob {
			return true, nil
		}
	}
	return false, nil
}
