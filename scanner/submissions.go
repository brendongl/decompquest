package main

// The hourly job for projects whose own team submitted them:
//
//	GITHUB_TOKEN=… go run ./scanner -submissions https://api.decompquest.com/v1/projects
//
// It takes nothing but repository names from the service. Everything else is read again from the repositories, and
// projcheck.Decide applies fixed rules. It rewrites registry/{submissions,pins,projects,launch}.json and
// app/projects.json. The workflow opens a pull request with the result; tools/ci/registry_merge.py says whether
// that pull request could merge by itself.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/sparecycles/sparecycles/internal/projcheck"
	"github.com/sparecycles/sparecycles/internal/teamfile"
)

const (
	newPerRun = 10  // a flood of names must not crowd out the projects already listed
	maxListed = 500 // more than this needs a person
)

type submission struct {
	Repo   string `json:"repo"`
	Was    string `json:"was,omitempty"` // the name it was submitted under, after a rename
	RepoID int64  `json:"repoId,omitempty"`
	projcheck.Verdict
	Project *Project `json:"project,omitempty"` // the catalogue entry while it is listed or being checked

	team          *teamfile.File // read in this run
	defaultBranch string
}

type submissionsFile struct {
	Schema   int          `json:"schema"`
	Projects []submission `json:"projects"`
}

type review struct {
	Repo    string `json:"repo"`
	Scripts string `json:"scripts"`          // copied from submissions.json after reading the scripts of that commit
	Commit  string `json:"commit,omitempty"` // the commit that was read; people can build it even when newer scripts wait again
	By      string `json:"by"`
	At      string `json:"at"`
	Note    string `json:"note,omitempty"`
}

type reviewsFile struct {
	Schema   int      `json:"schema"`
	Projects []review `json:"projects"`
}

func readData(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func encode(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return append(b, '\n')
}

// submittedNames reads the service's list. It is a list of names from strangers, nothing more.
func submittedNames(u string) ([]string, error) {
	if !strings.HasPrefix(u, "https://") {
		b, err := os.ReadFile(u) // a local file, for tests and for a run without the service
		if err != nil {
			return nil, err
		}
		return parseNames(b)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the service answered %s", resp.Status)
	}
	return parseNames(b)
}

func parseNames(b []byte) ([]string, error) {
	var in struct {
		Repos []string `json:"repos"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range in.Repos {
		if teamfile.GoodRepo(r) {
			out = append(out, r)
		}
	}
	return out, nil
}

type lister struct {
	gh     *projcheck.GitHub
	python string
	root   string // of our own repository
	start  bool   // take today's scripts as they are for projects without a pin
}

// run judges every submitted project again and writes the registry files.
func (l lister) run(ctx context.Context, names []string) error {
	at := func(p string) string { return filepath.Join(l.root, filepath.FromSlash(p)) }
	var subs submissionsFile
	var reviews reviewsFile
	var projects []Project
	var pins pinsFile
	for path, v := range map[string]any{"registry/pins.json": &pins, "registry/submissions.json": &subs, "internal/projcheck/reviewed.json": &reviews, "registry/projects.json": &projects} {
		if err := readData(at(path), v); err != nil {
			return err
		}
	}
	launch, err := os.ReadFile(at("registry/launch.json"))
	if err != nil {
		return err
	}
	if subs.Schema != 1 || pins.Schema != 1 || reviews.Schema != 1 {
		return errors.New("unknown registry version")
	}

	was := append([]Project(nil), projects...)
	ours := map[string]bool{} // entries this job made from a team's own file: judge keeps their commit
	for _, s := range subs.Projects {
		ours[strings.ToLower(s.Repo)] = s.Project != nil
	}
	l.advance(ctx, &pins, reviews.Projects, projects, ours)
	seen := map[string]bool{}
	for _, s := range subs.Projects {
		seen[strings.ToLower(s.Repo)], seen[strings.ToLower(s.Was)] = true, true
	}
	fresh := 0
	for _, n := range names {
		if key := strings.ToLower(n); !seen[key] && fresh < newPerRun && len(subs.Projects) < maxListed {
			seen[key] = true
			fresh++
			subs.Projects = append(subs.Projects, submission{Repo: n})
		}
	}

	var out []submission
	for i, s := range subs.Projects {
		if ctx.Err() != nil {
			out = append(out, subs.Projects[i:]...)
			break
		}
		next, err := l.judge(ctx, s, reviews.Projects, projects, pins)
		var limit *projcheck.LimitError
		if errors.As(err, &limit) { // keep the last decision for everything not reached
			log.Printf("GitHub's limit is used up, %d projects wait for the next run", len(subs.Projects)-i)
			for _, s := range subs.Projects[i:] {
				if s.State != "" {
					out = append(out, s)
				}
			}
			break
		}
		if err != nil {
			log.Printf("%s: could not be read now: %v", s.Repo, err)
			if s.State != "" {
				out = append(out, s)
			}
			continue
		}
		log.Printf("%s: %s %s", next.Repo, next.State, next.Reason)
		out = append(out, next)
	}
	// Two submitted names can turn out to be one repository.
	ids, kept := map[int64]bool{}, []submission{}
	for _, s := range out {
		if s.RepoID != 0 && ids[s.RepoID] {
			continue
		}
		ids[s.RepoID] = true
		kept = append(kept, s)
	}
	subs.Projects = kept
	projects = overlay(projects, subs.Projects, pins)
	if launch, err = launchRows(launch, subs.Projects); err != nil {
		return err
	}
	list := encode(projects)
	if reflect.DeepEqual(was, projects) { // only how it is written would change
		if list, err = os.ReadFile(at("registry/projects.json")); err != nil {
			return err
		}
	}
	for path, b := range map[string][]byte{"registry/pins.json": encode(pins), "registry/submissions.json": encode(subs), "registry/projects.json": list, "app/projects.json": list, "registry/launch.json": launch} {
		if err := os.WriteFile(at(path), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (l lister) judge(ctx context.Context, s submission, reviews []review, projects []Project, pins pinsFile) (submission, error) {
	f, err := l.gh.Inspect(s.Repo, "")
	if errors.Is(err, projcheck.ErrNotFound) {
		s.Verdict = projcheck.Verdict{State: projcheck.Gone, Reason: "The repository is gone or private."}
		s.Project = nil
		return s, nil
	}
	if err != nil {
		return s, err
	}
	old := projcheck.Known{RepoID: s.RepoID, Approval: s.Approval}
	approved := reviewed(reviews, f.Repo)
	old.Reviewed = approved.Scripts
	if p := pins.find(f.Repo); p != nil && p.RepoID == f.RepoID {
		old.Config = p.Config
		if old.Approval == nil { // it worked here before it was submitted
			old.Approval = &projcheck.Approval{Commit: p.Commit, Scripts: p.Scripts, How: p.How}
		}
	}
	var entry *Project
	for i := range projects {
		if strings.EqualFold(projects[i].Repo, f.Repo) || strings.EqualFold(projects[i].Repo, s.Repo) {
			entry = &projects[i]
		}
	}
	check, config := projcheck.ScriptCheck{}, ""
	if f.Team != nil {
		if check, err = projcheck.CheckConfigure(ctx, l.python, f.Configure); err != nil {
			return s, err
		}
		if config, err = l.gh.ConfigProblem(f); err != nil {
			return s, err
		}
	}
	v := projcheck.Decide(f, check, config, old)
	if v.Agreed && (v.Held || v.State == projcheck.Checking && v.Approval == nil) {
		from := ""
		if old.Approval != nil {
			from = old.Approval.Commit
		}
		at, _, err := l.atReview(ctx, f.Repo, f.Version, from, approved, old)
		if err != nil {
			return s, err
		}
		if at != nil && at.RepoID == f.RepoID {
			at.Team, at.Branch, at.WorkBranch = f.Team, f.Branch, f.WorkBranch
			if older := projcheck.Decide(at, check, "", projcheck.Known{RepoID: old.RepoID, Approval: &projcheck.Approval{
				Commit: at.Commit, Scripts: projcheck.ScriptsHash(at.Look, check), How: projcheck.ByReview}}); older.State == projcheck.Listed {
				older.Approval = &projcheck.Approval{Commit: at.Commit, Scripts: approved.Scripts, How: projcheck.ByReview}
				older.Scripts, older.Held, older.Details = v.Scripts, true, v.Details
				older.Reason = "The build scripts changed. People keep working from the last checked version until a person has looked at the new ones."
				f, v = at, older
			}
		}
	}
	if v.State == projcheck.NeedsLook && s.RepoID != 0 && s.RepoID != f.RepoID {
		s.Verdict, s.Project = v, nil
		s.Approval = nil
		return s, nil // keep the first repository's number: that is the one that agreed
	}
	if !strings.EqualFold(s.Repo, f.Repo) && s.Was == "" {
		s.Was = s.Repo
	}
	s.Repo, s.RepoID, s.Verdict, s.Project = f.Repo, f.RepoID, v, nil
	s.team, s.defaultBranch = f.Team, f.Branch
	if v.State == projcheck.Listed || v.State == projcheck.Checking {
		s.Project = entryFor(f, v, entry)
	}
	return s, nil
}

// entryFor builds the catalogue entry. entry is the one we already have, if any: its id is on people's computers.
func entryFor(f *projcheck.Facts, v projcheck.Verdict, entry *Project) *Project {
	p := Project{Repo: f.Repo, Branch: f.Branch, Game: f.Game, Console: f.Console, Region: f.Region, Version: f.Version, Revision: f.Revision,
		LastActivity: f.LastActivity, AIPolicy: "welcomes", AIEvidence: teamfile.Name + ": the team accepts AI-assisted pull requests",
		ProgressPct: f.ProgressPct, Template: f.Template, Report: f.Report, OrigDir: f.OrigDir, DolPath: f.DolPath, SHA1: f.SHA1, Rules: f.Guide, Finished: f.Finished}
	if f.WorkBranch != "" {
		p.Branch = f.WorkBranch
	}
	if entry != nil {
		p.ID, p.Emoji, p.Color = entry.ID, entry.Emoji, entry.Color
		if entry.Game != "" {
			p.Game = entry.Game
		}
	} else {
		p.Emoji, p.Color = styleFor(p.Game, p.Console)
	}
	if v.Approval != nil {
		p.Supported, p.Pin = true, v.Approval.Commit
		if v.Held && entry != nil && entry.Pin == p.Pin { // the facts must describe the commit people build
			held := *entry
			held.LastActivity, held.ProgressPct, held.Finished = p.LastActivity, p.ProgressPct, p.Finished
			return &held
		}
	} else {
		p.Review = v.Reason
		p.SupportNote = v.Reason
	}
	return &p
}

// overlay puts submitted projects into the catalogue. The weekly search uses it too, so it cannot undo them.
func overlay(projects []Project, subs []submission, pins pinsFile) []Project {
	used := map[string]bool{}
	for _, p := range projects {
		used[p.ID] = true
	}
	for i := range subs {
		s := &subs[i]
		at := -1
		for j := range projects {
			if strings.EqualFold(projects[j].Repo, s.Repo) || s.Was != "" && strings.EqualFold(projects[j].Repo, s.Was) {
				at = j
			}
		}
		if s.Project == nil {
			if at < 0 {
				continue
			}
			// An entry this job made is taken away, and so is a project that said no. What our own search found goes
			// back to being a search result.
			e := projects[at]
			ours := e.Review != "" || e.Pin != "" && pins.find(e.Repo) == nil
			if ours || s.State == projcheck.Refused && !e.Finished {
				projects = append(projects[:at:at], projects[at+1:]...)
			}
			continue
		}
		if at >= 0 {
			if s.Project.ID != "" {
				used[projects[at].ID] = false
				projects[at] = *s.Project
				used[s.Project.ID] = true
				continue
			}
			s.Project.ID = projects[at].ID
			projects[at] = *s.Project
			continue
		}
		if s.Project.ID == "" || used[s.Project.ID] {
			s.Project.ID = freeID(s.Repo, used)
		}
		used[s.Project.ID] = true
		projects = append(projects, *s.Project)
	}
	return projects
}

// freeID keeps to the ids the app accepts: lowercase letters, digits and "-", at most 41.
func freeID(repo string, used map[string]bool) string {
	id := makeID(repo, used)
	for n := 0; len(id) > 41 || id == "" || n > 0 && used[id]; n++ {
		base := strings.Trim(id[:min(len(id), 36)], "-")
		if id = strings.Trim(fmt.Sprintf("%s-%d", base, n+2), "-"); !used[id] {
			break
		}
	}
	return id
}

type launchRow struct {
	ID           string   `json:"id"`
	Repo         string   `json:"repo"`
	Consent      string   `json:"consent"`
	ConsentURL   string   `json:"consentUrl,omitempty"`
	MaxOpen      int      `json:"maxOpen"`
	Batch        int      `json:"batch"`
	Paused       bool     `json:"paused"`
	PauseReason  string   `json:"pauseReason,omitempty"`
	Rules        []string `json:"rules,omitempty"`
	ClaimIssue   bool     `json:"claimIssue,omitempty"`
	ClaimTitle   string   `json:"claimTitle,omitempty"`
	PullTitle    string   `json:"pullTitle,omitempty"`
	BranchPrefix string   `json:"branchPrefix,omitempty"`
	TargetBranch string   `json:"targetBranch,omitempty"`
	DoNotTouch   []string `json:"doNotTouch,omitempty"`
	ExtraCheck   string   `json:"extraCheck,omitempty"`
	AIConditions string   `json:"aiConditions,omitempty"`
	Contact      string   `json:"contact,omitempty"`
	ProgressURL  string   `json:"progressUrl,omitempty"`
}

// launchRows changes only the lines of submitted projects and leaves every other byte alone.
func launchRows(file []byte, subs []submission) ([]byte, error) {
	var in struct {
		Schema   int               `json:"schema"`
		Projects []json.RawMessage `json:"projects"`
	}
	if err := json.Unmarshal(file, &in); err != nil || in.Schema != 1 {
		return nil, errors.New("registry/launch.json could not be read")
	}
	for _, s := range subs {
		at, id := -1, ""
		for i, raw := range in.Projects {
			var r struct{ ID, Repo string }
			if json.Unmarshal(raw, &r) == nil && (strings.EqualFold(r.Repo, s.Repo) || s.Was != "" && strings.EqualFold(r.Repo, s.Was)) {
				at, id = i, r.ID
			}
		}
		if s.Project != nil {
			id = s.Project.ID
		}
		if id == "" {
			continue // never listed
		}
		row := launchRow{ID: id, Repo: s.Repo, Consent: "none", MaxOpen: 3, Batch: 3}
		if t := s.team; s.Agreed && t != nil && s.Project != nil {
			row = launchRow{ID: id, Repo: s.Repo, Consent: "agreed", ConsentURL: teamfile.URL(s.Repo, s.defaultBranch), MaxOpen: *t.MaxOpen, Batch: *t.Batch,
				Paused: t.Paused, PauseReason: t.PauseReason, Rules: t.Rules, ClaimIssue: t.Claim == "issue", ClaimTitle: t.ClaimTitle, PullTitle: t.PullTitle,
				BranchPrefix: t.BranchPrefix, TargetBranch: t.TargetBranch, DoNotTouch: t.DoNotTouch, ExtraCheck: t.ExtraCheck,
				AIConditions: t.AIConditions, Contact: t.Contact, ProgressURL: t.ProgressURL}
		} else if s.Agreed {
			continue // not read in this run: the line stays as it was
		} else if at < 0 {
			continue
		}
		if at >= 0 {
			var now launchRow
			if json.Unmarshal(in.Projects[at], &now) == nil && reflect.DeepEqual(now, row) {
				continue
			}
		}
		b, _ := json.Marshal(row)
		if at < 0 {
			in.Projects = append(in.Projects, b)
		} else {
			in.Projects[at] = b
		}
	}
	var out bytes.Buffer
	out.WriteString("{\n  \"schema\": 1,\n  \"projects\": [\n")
	for i, raw := range in.Projects {
		out.WriteString("    ")
		out.Write(raw)
		if i < len(in.Projects)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("  ]\n}\n")
	return out.Bytes(), nil
}

// submittedOverlay is for the weekly search.
func submittedOverlay(projects []Project, path string, pins pinsFile) ([]Project, error) {
	var subs submissionsFile
	if err := readData(path, &subs); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return projects, nil
		}
		return nil, err
	}
	sort.SliceStable(subs.Projects, func(i, j int) bool { return subs.Projects[i].RepoID < subs.Projects[j].RepoID })
	return overlay(projects, subs.Projects, pins), nil
}
