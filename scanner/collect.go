package main

// What a review request is made from: one project's build scripts, saved as plain files. Nothing in them runs here.
// tools/ci/review_requests.py reads the folder.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sparecycles/sparecycles/internal/projcheck"
)

const maxScript = 2 << 20

type collected struct {
	Repo    string   `json:"repo"`
	Commit  string   `json:"commit"`
	Before  string   `json:"before,omitempty"` // the last approved commit
	Scripts string   `json:"scripts"`
	Game    string   `json:"game"`
	Console string   `json:"console"`
	Ready   bool     `json:"ready"`           // an approval of these scripts would be enough
	Why     string   `json:"why,omitempty"`   // when it would not
	Notes   []string `json:"notes,omitempty"` // what the fixed checks remarked
	// Saved as FOLDER/new/N and FOLDER/old/N, N being the place in the list: a name from a stranger is never a path here.
	New []savedScript `json:"new"`
	Old []savedScript `json:"old,omitempty"`
}

type savedScript struct {
	projcheck.Script
	Saved bool `json:"saved"` // false: too long, or not a plain file
}

func collect(ctx context.Context, gh *projcheck.GitHub, python, repo, version, expect, before, out string) error {
	f, err := gh.Inspect(repo, version)
	if err != nil {
		return err
	}
	check, err := projcheck.CheckConfigure(ctx, python, f.Configure)
	if err != nil {
		return err
	}
	config, err := gh.ConfigProblem(f)
	if err != nil {
		return err
	}
	// The same decision the listing job will make once the approval is there.
	how, notes, scripts := projcheck.Approve(f, check, config, projcheck.Known{RepoID: f.RepoID, Reviewed: projcheck.ScriptsHash(f.Look, check)})
	c := collected{Repo: f.Repo, Commit: f.Commit, Before: before, Scripts: scripts, Game: f.Game, Console: f.Console, Notes: notes}
	switch {
	case scripts != expect:
		c.Why = "the scripts changed again"
	case how == projcheck.ByTemplate:
		c.Why = "they are the public template's own scripts and need no approval"
	case how != projcheck.ByReview:
		c.Why = "an approval of the scripts would not be enough"
	default:
		c.Ready = true
	}
	if c.Ready {
		if c.New, err = save(gh, f.Repo, f.Commit, f.Files, filepath.Join(out, "new")); err != nil {
			return err
		}
		if before != "" {
			tree, err := gh.Tree(f.Repo, before)
			if err != nil {
				return err
			}
			if tree.Truncated {
				return errors.New("the old file list is too long")
			}
			if c.Old, err = save(gh, f.Repo, before, tree, filepath.Join(out, "old")); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "info.json"), encode(c), 0o644)
}

func save(gh *projcheck.GitHub, repo, commit string, tree projcheck.Tree, dir string) ([]savedScript, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var list []savedScript
	for _, s := range tree.ScriptFiles() {
		list = append(list, savedScript{Script: s})
	}
	var wait sync.WaitGroup
	errs, slots := make([]error, len(list)), make(chan struct{}, 8)
	for i := range list {
		s := &list[i]
		if s.Size > maxScript || !strings.HasPrefix(s.Mode, "100") {
			continue
		}
		wait.Add(1)
		slots <- struct{}{}
		go func(i int) {
			defer func() { <-slots; wait.Done() }()
			b, err := gh.File(repo, commit, s.Path, maxScript)
			if err != nil {
				errs[i] = fmt.Errorf("%s: %w", s.Path, err)
				return
			}
			sum := sha1.Sum(append([]byte(fmt.Sprintf("blob %d\x00", len(b))), b...)) // git's own name for this content
			if hex.EncodeToString(sum[:]) != s.SHA {
				errs[i] = fmt.Errorf("%s is not the file the hash covers", s.Path)
				return
			}
			s.Saved = true
			errs[i] = os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), b, 0o644)
		}(i)
	}
	wait.Wait()
	return list, errors.Join(errs...)
}
