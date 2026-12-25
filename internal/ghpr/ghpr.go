// Package ghpr opens or updates a pull request using only the GitHub REST API (no git needed).
package ghpr

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	Token string
	HTTP  *http.Client
	API   string // default https://api.github.com; tests point it at a local server
	Cache *Cache // optional: remembers read answers so an unchanged page costs nothing to ask for again
}

// APIError is any answer from GitHub that is not a success.
type APIError struct {
	Code int
	Text string
}

func (e *APIError) Error() string { return e.Text }

// RateLimitError means GitHub asked us to wait. Nothing should be asked again before Until.
type RateLimitError struct{ Until time.Time }

func (e *RateLimitError) Error() string {
	return "GitHub asked us to wait until " + e.Until.Format("15:04")
}

// RefusedError means GitHub clearly said no to the pull request. Asking again soon gives the same answer.
type RefusedError struct{ Err error }

func (e *RefusedError) Error() string { return e.Err.Error() }
func (e *RefusedError) Unwrap() error { return e.Err }

// refused tells a clear no from an answer that leaves open whether the request was carried out.
func refused(err error) bool {
	switch code := StatusCode(err); code {
	case 401, 408, 409, 425, 429:
		return false
	default:
		return code >= 400 && code < 500
	}
}

// StatusCode returns the HTTP status inside err, or 0.
func StatusCode(err error) int {
	var e *APIError
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

func rateLimited(resp *http.Response, body string) error {
	if resp.StatusCode != 403 && resp.StatusCode != 429 {
		return nil
	}
	now := time.Now()
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
		return &RateLimitError{now.Add(time.Duration(min(max(s, 1), 86400)) * time.Second)}
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		until := now.Add(time.Hour)
		if s, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			if t := time.Unix(s, 0); t.After(now) && t.Before(now.Add(2*time.Hour)) {
				until = t
			}
		}
		return &RateLimitError{until}
	}
	if resp.StatusCode == 429 || strings.Contains(strings.ToLower(body), "rate limit") {
		return &RateLimitError{now.Add(5 * time.Minute)}
	}
	return nil
}

func (c *Client) do(method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = strings.NewReader(string(b))
	}
	api := strings.TrimRight(c.API, "/")
	if api == "" {
		api = "https://api.github.com"
	}
	req, err := http.NewRequest(method, api+"/"+path, body)
	if err != nil {
		return err
	}
	var saved cached
	if method == "GET" && c.Cache != nil && out != nil {
		if saved = c.Cache.get(path); saved.ETag != "" {
			req.Header.Set("If-None-Match", saved.ETag)
		}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "SpareCycles")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	h := c.HTTP
	if h == nil {
		h = &http.Client{Timeout: 90 * time.Second}
	}
	resp, err := h.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && saved.ETag != "" {
		return json.Unmarshal(saved.Body, out)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || len(b) > maxAnswer {
		return fmt.Errorf("GitHub %s %s: the answer could not be read completely", method, path)
	}
	if err := rateLimited(resp, string(b)); err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &APIError{resp.StatusCode, fmt.Sprintf("GitHub %s %s: %s", method, path, resp.Status+" "+trim(string(b)))}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return err
	}
	if tag := resp.Header.Get("ETag"); method == "GET" && c.Cache != nil && tag != "" {
		if small, err := json.Marshal(out); err == nil { // only the fields we use
			c.Cache.put(path, cached{ETag: tag, Body: small, At: time.Now()})
		}
	}
	return nil
}

func trim(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

// Submission is a batch of file changes on top of BaseCommit of Upstream.
type Submission struct {
	Upstream   string             // owner/repo
	BaseBranch string             // PR target branch
	BaseCommit string             // commit the changes were made on
	Branch     string             // head branch name in the fork
	Files      map[string]*string // path -> new content (nil = delete)
	Title      string
	Body       string
	Message    string
	User       string       // when set, the signed-in account must be this one
	BeforeOpen func() error // last look right before the pull request is opened; an error stops it
	Drop       []string     // our branches from earlier tries that led to no pull request; removed first
	Refresh    bool         // the title and body describe everything on the branch: rewrite them on an open PR
}

type Result struct {
	PRURL    string
	PRNumber int
	Fork     string
}

// Submit forks Upstream (if needed), writes one commit with Files onto Branch, and opens or reuses a PR.
func (c *Client) Submit(s Submission) (Result, error) {
	var me struct {
		Login string `json:"login"`
	}
	if err := c.do("GET", "user", nil, &me); err != nil {
		return Result{}, err
	}
	if s.User != "" && !strings.EqualFold(me.Login, s.User) {
		return Result{}, fmt.Errorf("GitHub is signed in as %s, but %s agreed to send this work", me.Login, s.User)
	}
	var fork struct {
		FullName string `json:"full_name"`
	}
	if err := c.do("POST", "repos/"+s.Upstream+"/forks", map[string]any{"default_branch_only": false}, &fork); err != nil {
		if refused(err) {
			err = &RefusedError{err}
		}
		return Result{}, err
	}
	// forks are created asynchronously
	for i := 0; i < 30; i++ {
		if c.do("GET", "repos/"+fork.FullName, nil, nil) == nil {
			break
		}
		time.Sleep(2 * time.Second)
	}
	_ = c.do("POST", "repos/"+fork.FullName+"/merge-upstream", map[string]any{"branch": s.BaseBranch}, nil)

	for _, old := range s.Drop {
		_ = c.DeleteBranch(fork.FullName, old)
	}

	// parent: existing head branch if we already have one (stack commits on the open PR), else BaseCommit
	parent := s.BaseCommit
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	branchExists := c.do("GET", "repos/"+fork.FullName+"/git/ref/heads/"+s.Branch, nil, &ref) == nil
	if branchExists {
		parent = ref.Object.SHA
	}
	var pc struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := c.do("GET", "repos/"+fork.FullName+"/git/commits/"+parent, nil, &pc); err != nil {
		return Result{}, fmt.Errorf("base commit not in fork yet: %w", err)
	}
	var tree []map[string]any
	for path, content := range s.Files {
		if content == nil {
			// An earlier batch on this branch may have removed it already, and GitHub rejects the
			// whole tree ("BadObjectState") when asked to delete a file that is not there.
			err := c.do("GET", "repos/"+fork.FullName+"/contents/"+(&url.URL{Path: path}).EscapedPath()+"?ref="+parent, nil, nil)
			if err != nil && strings.Contains(err.Error(), " 404 ") {
				continue
			}
			if err != nil {
				return Result{}, err
			}
			tree = append(tree, map[string]any{"path": path, "mode": "100644", "type": "blob", "sha": nil})
			continue
		}
		var blob struct {
			SHA string `json:"sha"`
		}
		if err := c.do("POST", "repos/"+fork.FullName+"/git/blobs", map[string]any{
			"content": base64.StdEncoding.EncodeToString([]byte(*content)), "encoding": "base64"}, &blob); err != nil {
			return Result{}, err
		}
		tree = append(tree, map[string]any{"path": path, "mode": "100644", "type": "blob", "sha": blob.SHA})
	}
	var nt struct {
		SHA string `json:"sha"`
	}
	if err := c.do("POST", "repos/"+fork.FullName+"/git/trees", map[string]any{"base_tree": pc.Tree.SHA, "tree": tree}, &nt); err != nil {
		return Result{}, err
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := c.do("POST", "repos/"+fork.FullName+"/git/commits", map[string]any{
		"message": s.Message, "tree": nt.SHA, "parents": []string{parent}}, &commit); err != nil {
		return Result{}, err
	}
	if branchExists {
		err := c.do("PATCH", "repos/"+fork.FullName+"/git/refs/heads/"+s.Branch, map[string]any{"sha": commit.SHA}, nil)
		if err != nil {
			return Result{}, err
		}
	} else if err := c.do("POST", "repos/"+fork.FullName+"/git/refs", map[string]any{"ref": "refs/heads/" + s.Branch, "sha": commit.SHA}, nil); err != nil {
		return Result{}, err
	}
	owner := strings.Split(fork.FullName, "/")[0]
	var open []struct {
		HTMLURL string `json:"html_url"`
		Number  int    `json:"number"`
	}
	_ = c.do("GET", "repos/"+s.Upstream+"/pulls?state=open&head="+owner+":"+s.Branch, nil, &open)
	if len(open) > 0 {
		if s.Refresh {
			if err := c.do("PATCH", fmt.Sprintf("repos/%s/pulls/%d", s.Upstream, open[0].Number),
				map[string]any{"title": s.Title, "body": s.Body}, nil); err != nil {
				return Result{}, err
			}
		}
		return Result{PRURL: open[0].HTMLURL, PRNumber: open[0].Number, Fork: fork.FullName}, nil
	}
	if s.BeforeOpen != nil {
		if err := s.BeforeOpen(); err != nil {
			if !branchExists {
				_ = c.DeleteBranch(fork.FullName, s.Branch)
			}
			return Result{}, err
		}
	}
	var pr struct {
		HTMLURL string `json:"html_url"`
		Number  int    `json:"number"`
	}
	if err := c.do("POST", "repos/"+s.Upstream+"/pulls", map[string]any{
		"title": s.Title, "head": owner + ":" + s.Branch, "base": s.BaseBranch, "body": s.Body, "maintainer_can_modify": true}, &pr); err != nil {
		if refused(err) {
			// Without a clear answer the branch stays: the pull request may exist, and its branch name finds it.
			if !branchExists {
				_ = c.DeleteBranch(fork.FullName, s.Branch)
			}
			err = &RefusedError{err}
		}
		return Result{}, err
	}
	return Result{PRURL: pr.HTMLURL, PRNumber: pr.Number, Fork: fork.FullName}, nil
}

// PRState returns "open", "merged" or "closed".
func (c *Client) PRState(repo string, number int) (string, error) {
	var pr struct {
		State  string `json:"state"`
		Merged bool   `json:"merged"`
	}
	if err := c.do("GET", fmt.Sprintf("repos/%s/pulls/%d", repo, number), nil, &pr); err != nil {
		return "", err
	}
	if pr.Merged {
		return "merged", nil
	}
	return pr.State, nil
}
