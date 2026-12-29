package main

// registry/pins.json: for every project people can work on, the one commit they build and a hash of the build
// scripts in it. The scripts themselves are never copied here. The hourly job moves a pin to the team's newest
// commit while the scripts stay the same, and holds it as soon as they change.

import (
	"context"
	"errors"
	"log"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/sparecycles/sparecycles/internal/projcheck"
)

type pin struct {
	Repo    string `json:"repo"`
	RepoID  int64  `json:"repoId"`
	Commit  string `json:"commit"`
	Scripts string `json:"scripts"`
	How     string `json:"how"`              // see projcheck.Approval
	Config  string `json:"config,omitempty"` // what the settings check already said at the starting point
	Held    string `json:"held,omitempty"`   // why newer code is not used
	// Waiting is the hash a reviewer copies to reviewed.json after reading the new scripts; Look is where to start.
	Waiting string   `json:"waiting,omitempty"`
	Look    []string `json:"look,omitempty"`
}

type pinsFile struct {
	Schema   int    `json:"schema"`
	Note     string `json:"note"`
	Projects []pin  `json:"projects"`
}

func (f *pinsFile) find(repo string) *pin {
	for i := range f.Projects {
		if strings.EqualFold(f.Projects[i].Repo, repo) {
			return &f.Projects[i]
		}
	}
	return nil
}

func reviewed(reviews []review, repo string) review {
	for _, r := range reviews {
		if strings.EqualFold(r.Repo, repo) {
			return r
		}
	}
	return review{}
}

// atReview reads the commit a person approved, for a team that has changed its scripts again since. nil means the
// approval does not help: it names no commit, is older than what people build, or is not about these scripts.
func (l lister) atReview(ctx context.Context, repo, version, from string, r review, old projcheck.Known) (*projcheck.Facts, string, error) {
	if !fullCommit.MatchString(r.Commit) || r.Commit == from || old.Approval != nil && old.Approval.Scripts == r.Scripts {
		return nil, "", nil
	}
	if from != "" {
		if later, err := l.gh.Ahead(repo, from, r.Commit); err != nil || !later {
			return nil, "", err
		}
	}
	f, err := l.gh.InspectAt(repo, version, r.Commit)
	if errors.Is(err, projcheck.ErrNotFound) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	check, err := projcheck.CheckConfigure(ctx, l.python, f.Configure)
	if err != nil {
		return nil, "", err
	}
	config, err := l.gh.ConfigProblem(f)
	if err != nil {
		return nil, "", err
	}
	old.Reviewed = r.Scripts
	how, _, scripts := projcheck.Approve(f, check, config, old)
	if how != projcheck.ByReview || scripts != r.Scripts {
		return nil, "", nil
	}
	return f, config, nil
}

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// advance brings the pins up to date and writes them into the catalogue. A project it cannot read keeps its pin.
func (l lister) advance(ctx context.Context, pins *pinsFile, reviews []review, projects []Project, submitted map[string]bool) {
	limited := false
	for i := range projects {
		p := &projects[i]
		if !p.Supported || p.Template != "dtk" {
			continue
		}
		row := pins.find(p.Repo)
		if row == nil && submitted[strings.ToLower(p.Repo)] {
			continue
		}
		if !limited && ctx.Err() == nil {
			next, err := l.nextPin(ctx, row, p, reviewed(reviews, p.Repo))
			var limit *projcheck.LimitError
			limited = errors.As(err, &limit)
			switch {
			case err != nil:
				log.Printf("pin %s: could not be read now: %v", p.Repo, err)
			case next == nil:
				log.Printf("pin %s: none, nobody has checked its build scripts", p.Repo)
			case row != nil:
				*row = *next
			default:
				pins.Projects = append(pins.Projects, *next)
				row = next
			}
		}
		if row != nil {
			p.Pin = row.Commit
		}
	}
	sort.SliceStable(pins.Projects, func(i, j int) bool {
		return strings.ToLower(pins.Projects[i].Repo) < strings.ToLower(pins.Projects[j].Repo)
	})
}

// nextPin decides where a pin goes. nil means there is nothing to build yet.
func (l lister) nextPin(ctx context.Context, row *pin, p *Project, approved review) (*pin, error) {
	head, err := l.gh.Head(p.Repo, p.Branch)
	if row != nil && errors.Is(err, projcheck.ErrNotFound) {
		return row.hold("The repository or its branch is gone.", "", nil), nil
	}
	if err != nil {
		return nil, err
	}
	if row != nil && head == row.Commit {
		return row.hold("", "", nil), nil
	}
	f, err := l.gh.Inspect(p.Repo, p.Version)
	if err != nil {
		return nil, err
	}
	if row != nil && row.RepoID != f.RepoID {
		return row.hold("Another repository now uses this name.", "", nil), nil
	}
	if branch := f.Branch; branch != p.Branch && f.WorkBranch != p.Branch {
		if row == nil {
			return nil, errors.New("the catalogue names another branch")
		}
		return row.hold("The team's main branch is now "+branch+".", "", nil), nil
	}
	check, err := projcheck.CheckConfigure(ctx, l.python, f.Configure)
	if err != nil {
		return nil, err
	}
	config, err := l.gh.ConfigProblem(f)
	if err != nil {
		return nil, err
	}
	old := projcheck.Known{RepoID: f.RepoID, Reviewed: approved.Scripts}
	if row != nil {
		old.Approval, old.Config = &projcheck.Approval{Commit: row.Commit, Scripts: row.Scripts, How: row.How}, row.Config
	}
	how, why, scripts := projcheck.Approve(f, check, config, old)
	fits := func(f *projcheck.Facts) bool { // the catalogue has to describe the commit people build
		return f.Template == p.Template && f.Version == p.Version && f.SHA1 == p.SHA1 && f.DolPath == p.DolPath && f.OrigDir == p.OrigDir && f.Report == p.Report
	}
	same := fits(f)
	if how == "" {
		from := ""
		if row != nil {
			from = row.Commit
		}
		at, config, err := l.atReview(ctx, p.Repo, p.Version, from, approved, old)
		if err != nil {
			return nil, err
		}
		if at != nil && at.RepoID == f.RepoID && fits(at) {
			row = &pin{Repo: p.Repo, RepoID: f.RepoID, Commit: at.Commit, Scripts: approved.Scripts, How: projcheck.ByReview, Config: config}
		}
	}
	next := &pin{Repo: p.Repo, RepoID: f.RepoID, Commit: f.Commit, Scripts: scripts, How: how}
	if config != "" && config == old.Config {
		next.Config = config
	}
	switch {
	case !same && row == nil:
		return nil, errors.New("the catalogue's file names or checksum are not the ones in the repository")
	case !same:
		return row.hold("The game file, its checksum or a folder name changed. The catalogue has to change with it.", scripts, why), nil
	case how != "":
		return next, nil
	case row != nil && config != row.Config:
		return row.hold("The settings files changed in a way that needs a look.", scripts, why), nil
	case row != nil:
		return row.hold("The build scripts changed.", scripts, why), nil
	case l.start:
		next.How, next.Config = projcheck.ByStart, config
		return next, nil
	}
	return nil, nil
}

func (r pin) hold(reason, scripts string, look []string) *pin {
	r.Held, r.Waiting, r.Look = reason, scripts, projcheck.Some(look)
	return &r
}

// pinnedOverlay is for the weekly search, which reads every project at its newest commit. People build the pinned
// one, so what describes the build stays as it was until the hourly job moves the pin.
func pinnedOverlay(projects []Project, before, path string) (pinsFile, error) {
	var pins pinsFile
	var old []Project
	for file, v := range map[string]any{path: &pins, before: &old} {
		if err := readData(file, v); err != nil && !errors.Is(err, os.ErrNotExist) {
			return pins, err
		}
	}
	for i := range projects {
		p := &projects[i]
		row := pins.find(p.Repo)
		if row == nil || !p.Supported || p.Template != "dtk" {
			continue
		}
		p.Pin = row.Commit
		for _, o := range old {
			if strings.EqualFold(o.Repo, p.Repo) && o.Supported && o.Pin != "" {
				p.Version, p.Revision, p.Region, p.SHA1 = o.Version, o.Revision, o.Region, o.SHA1
				p.DolPath, p.OrigDir, p.Report = o.DolPath, o.OrigDir, o.Report
			}
		}
	}
	return pins, nil
}
