// Package ghpr opens or updates a pull request using only the GitHub REST API (no git needed).
package ghpr

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	Token string
	HTTP  *http.Client
}

func (c *Client) do(method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, "https://api.github.com/"+path, body)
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
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub %s %s: %s", method, path, resp.Status+" "+trim(string(b)))
	}
	if out != nil {
		return json.Unmarshal(b, out)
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
	Refresh    bool // the title and body describe everything on the branch: rewrite them on an open PR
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
	var fork struct {
		FullName string `json:"full_name"`
	}
	if err := c.do("POST", "repos/"+s.Upstream+"/forks", map[string]any{"default_branch_only": false}, &fork); err != nil {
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
	parents := []string{parent}
	// A refresh describes the full verified batch. Keep branch history, but rebuild
	// its tree from the pinned upstream so omitted files cannot survive an update.
	treeBase := parent
	if s.Refresh && parent != s.BaseCommit {
		treeBase = s.BaseCommit
		parents = append(parents, s.BaseCommit)
	}
	var pc struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := c.do("GET", "repos/"+fork.FullName+"/git/commits/"+treeBase, nil, &pc); err != nil {
		return Result{}, fmt.Errorf("base commit not in fork yet: %w", err)
	}
	var tree []map[string]any
	for path, content := range s.Files {
		if content == nil {
			// An earlier batch on this branch may have removed it already, and GitHub rejects the
			// whole tree ("BadObjectState") when asked to delete a file that is not there.
			err := c.do("GET", "repos/"+fork.FullName+"/contents/"+(&url.URL{Path: path}).EscapedPath()+"?ref="+treeBase, nil, nil)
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
		"message": s.Message, "tree": nt.SHA, "parents": parents}, &commit); err != nil {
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
	if err := c.do("GET", "repos/"+s.Upstream+"/pulls?state=open&head="+owner+":"+s.Branch, nil, &open); err != nil {
		return Result{}, err
	}
	if len(open) > 0 {
		if s.Refresh {
			if err := c.do("PATCH", fmt.Sprintf("repos/%s/pulls/%d", s.Upstream, open[0].Number),
				map[string]any{"title": s.Title, "body": s.Body}, nil); err != nil {
				return Result{}, err
			}
		}
		return Result{PRURL: open[0].HTMLURL, PRNumber: open[0].Number, Fork: fork.FullName}, nil
	}
	var pr struct {
		HTMLURL string `json:"html_url"`
		Number  int    `json:"number"`
	}
	if err := c.do("POST", "repos/"+s.Upstream+"/pulls", map[string]any{
		"title": s.Title, "head": owner + ":" + s.Branch, "base": s.BaseBranch, "body": s.Body, "maintainer_can_modify": true}, &pr); err != nil {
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
