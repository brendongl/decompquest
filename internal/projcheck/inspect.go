package projcheck

import (
	"encoding/json"
	"errors"
	"math"
	"path"
	"strings"

	"github.com/sparecycles/sparecycles/internal/teamfile"
)

// Facts is what a repository's own public files say. It goes to the browser as it is: whoever shows it must
// escape it, because a stranger wrote most of it.
type Facts struct {
	Repo         string   `json:"repo"`
	RepoID       int64    `json:"repoId"`
	Branch       string   `json:"branch"`               // the default branch, where the team's file is
	WorkBranch   string   `json:"workBranch,omitempty"` // where the team wants pull requests, when it is another one
	Commit       string   `json:"commit"`
	Fork         bool     `json:"fork,omitempty"`
	Archived     bool     `json:"archived,omitempty"`
	LastActivity string   `json:"lastActivity,omitempty"`
	Game         string   `json:"game"`
	Console      string   `json:"console"`
	Region       string   `json:"region"`
	Version      string   `json:"version"`
	Versions     []string `json:"versions,omitempty"` // to choose from
	Revision     string   `json:"revision,omitempty"`
	SHA1         string   `json:"sha1"`
	DolPath      string   `json:"dolPath,omitempty"`
	OrigDir      string   `json:"origDir,omitempty"`
	Report       string   `json:"report,omitempty"`
	Template     string   `json:"template"` // "dtk" when built on the public decomp-toolkit template
	ProgressPct  float64  `json:"progressPct"`
	ProgressURL  string   `json:"progressUrl"`
	Finished     bool     `json:"finished,omitempty"`
	Licence      string   `json:"licence"`
	Guide        string   `json:"guide"`    // contribution rules file
	AIPolicy     string   `json:"aiPolicy"` // welcomes | assisted | banned | none
	AIEvidence   string   `json:"aiEvidence,omitempty"`

	Look  Look           `json:"-"`
	Files Tree           `json:"-"`
	Team  *teamfile.File `json:"-"` // nil: no file, or one we cannot use
	// TeamProblem: the file is there but says something we cannot use.
	TeamProblem string `json:"-"`
	Configure   []byte `json:"-"`
}

func missing(err error) bool { return errors.Is(err, ErrNotFound) || errors.Is(err, ErrTooBig) }

// Inspect reads a repository at one exact commit of its default branch. version is the game version to use, or "".
// An error means "could not be read just now" or ErrNotFound; it is never a judgement about the project.
func (g *GitHub) Inspect(name, version string) (*Facts, error) { return g.InspectAt(name, version, "") }

// InspectAt reads one given commit instead of the newest. The team's file is read there too, so whoever uses this
// for a submitted project has to take the agreement from Inspect.
func (g *GitHub) InspectAt(name, version, commit string) (*Facts, error) {
	r, err := g.Repo(name)
	if err != nil {
		return nil, err
	}
	f := &Facts{Repo: r.FullName, RepoID: r.ID, Branch: r.DefaultBranch, Fork: r.Fork, Archived: r.Archived, LastActivity: r.PushedAt, AIPolicy: "none"}
	if s := r.License.SPDX; s != "" && s != "NOASSERTION" {
		f.Licence = s
	}
	if !teamfile.GoodBranch(f.Branch) {
		return nil, ErrNotFound
	}
	if f.Commit = commit; commit == "" {
		if f.Commit, err = g.Head(f.Repo, f.Branch); err != nil {
			return nil, err
		}
	}
	if f.Files, err = g.Tree(f.Repo, f.Commit); err != nil {
		return nil, err
	}
	f.Look = f.Files.Check()
	read := func(p string, max int64) ([]byte, error) {
		if file, ok := f.Files.find(p); !ok || file.Size > max {
			return nil, nil
		}
		b, err := g.File(f.Repo, f.Commit, p, max)
		if missing(err) {
			return nil, nil
		}
		return b, err
	}

	if _, ok := f.Files.find(teamfile.Name); ok {
		b, err := read(teamfile.Name, teamfile.MaxBytes)
		if err != nil {
			return nil, err
		}
		t, bad := teamfile.Parse(b, f.Repo)
		if b == nil {
			bad = errors.New("the file is too long")
		}
		if bad != nil {
			f.TeamProblem = bad.Error()
		} else {
			f.Team = &t
			if t.Version != "" {
				version = t.Version
			}
		}
	}
	// The agreement always comes from the default branch. The code to work on may live on another one.
	if commit == "" && f.Team != nil && f.Team.TargetBranch != "" && f.Team.TargetBranch != f.Branch {
		sha, err := g.Head(f.Repo, f.Team.TargetBranch)
		if errors.Is(err, ErrNotFound) {
			f.TeamProblem, f.Team = "the branch named in \"targetBranch\" does not exist", nil
		} else if err != nil {
			return nil, err
		} else {
			f.WorkBranch, f.Commit = f.Team.TargetBranch, sha
			if f.Files, err = g.Tree(f.Repo, sha); err != nil {
				return nil, err
			}
			f.Look = f.Files.Check()
		}
	}

	// Documents that may speak about AI help.
	docs, agents, readme := map[string]string{}, []string{}, ""
	for _, file := range f.Files.Files {
		low := strings.ToLower(file.Path)
		dir, base := path.Dir(low), path.Base(low)
		if file.Type != "blob" || strings.Count(low, "/") > 1 || file.Size > 1<<20 {
			continue
		}
		top := dir == "."
		agent := top && (base == "agents.md" || base == "claude.md" || base == "gemini.md" || base == ".cursorrules") ||
			dir == ".github" && base == "copilot-instructions.md" || dir == "docs" && strings.HasPrefix(base, "agent")
		doc := agent || top && (strings.HasPrefix(base, "readme") || strings.HasPrefix(base, "contributing") || base == "ai_policy.md") ||
			dir == ".github" && (strings.HasSuffix(base, ".md") || strings.HasSuffix(base, ".txt")) ||
			dir == "docs" && strings.HasPrefix(base, "contributing")
		if !doc || len(docs) >= 12 {
			continue
		}
		b, err := read(file.Path, 1<<20)
		if err != nil {
			return nil, err
		}
		docs[file.Path] = string(b)
		if agent {
			agents = append(agents, file.Path)
		}
		if top && strings.HasPrefix(base, "readme") && (readme == "" || base == "readme.md") {
			readme = string(b)
		}
		if strings.HasPrefix(base, "contributing") && (f.Guide == "" || top) {
			f.Guide = file.Path
		}
	}
	pol := Classify(f.Repo, docs, agents)
	f.AIPolicy, f.AIEvidence = pol.Kind, pol.Evidence

	// Game, version and checksum, from the build settings.
	dd := g.progress(f.Repo)
	if f.Configure, err = read("configure.py", 2<<20); err != nil {
		return nil, err
	}
	var dirs []string
	for _, file := range f.Files.Files {
		if parts := strings.Split(file.Path, "/"); len(parts) == 3 && parts[0] == "config" && parts[2] == "config.yml" {
			dirs = append(dirs, parts[1])
		}
	}
	if len(dirs) <= 40 {
		f.Versions = dirs
	}
	var readErr error
	d, ok := ReadDTK(string(f.Configure), readme, dirs, version, dd.DefaultVersion, func(p string) string {
		b, err := read(p, 1<<20)
		if err != nil {
			readErr = err
		}
		return string(b)
	})
	if readErr != nil {
		return nil, readErr
	}
	if ok {
		f.Template, f.Version, f.Revision, f.SHA1, f.DolPath, f.OrigDir, f.Report = "dtk", d.Version, d.Revision, d.SHA1, d.DolPath, d.OrigDir, d.Report
	}
	if dd.Name != "" {
		f.Game, f.Console, f.ProgressURL = dd.Name, PlatformName(dd.Platform), "https://decomp.dev/"+f.Repo
		f.ProgressPct = Round2(dd.Measures.Matched)
		f.Finished = dd.Measures.Matched >= 99.995 || dd.Measures.Complete >= 99.995
		if f.Version == "" {
			f.Version = dd.DefaultVersion
		}
	}
	if f.Game == "" {
		f.Game = GameName(r, readme)
	}
	if f.Console == "" {
		f.Console = GuessConsole(r, readme, f.Version)
	}
	f.Region = RegionFromVersion(f.Version)
	f.Game = plainName(f.Game)
	if !teamfile.Plain(f.Version, 40) {
		f.Version = ""
	}
	return f, nil
}

func plainName(s string) string {
	s = strings.TrimSpace(show(s))
	if s == "" {
		return "Unknown game"
	}
	return s
}

type progressPage struct {
	Name           string `json:"name"`
	Platform       string `json:"platform"`
	DefaultVersion string `json:"default_version"`
	Measures       struct {
		Matched  float64 `json:"matched_code_percent"`
		Complete float64 `json:"complete_code_percent"`
	} `json:"measures"`
}

// progress asks the public progress list. No answer only means the number is unknown.
func (g *GitHub) progress(repo string) (d progressPage) {
	b, err := g.get(g.Progress+"/"+repo+".json", "application/json", 1<<20)
	if err != nil || json.Unmarshal(b, &d) != nil {
		return progressPage{}
	}
	for _, v := range []*float64{&d.Measures.Matched, &d.Measures.Complete} {
		*v = math.Min(100, math.Max(0, *v))
	}
	return d
}

// ConfigProblem checks every settings file decomp-toolkit reads for the chosen version. "" means fine.
func (g *GitHub) ConfigProblem(f *Facts) (string, error) {
	n := 0
	for _, file := range f.Files.Files {
		low := strings.ToLower(file.Path)
		if file.Type != "blob" || !strings.HasPrefix(file.Path, "config/"+f.Version+"/") ||
			!(strings.HasSuffix(low, ".yml") || strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, "splits.txt")) {
			continue
		}
		if n++; n > 150 || file.Size > 8<<20 {
			return "There are too many or too long settings files to check.", nil
		}
		b, err := g.File(f.Repo, f.Commit, file.Path, 8<<20)
		if err != nil {
			return "", err
		}
		if ConfigLeavesProject(low, string(b)) {
			return show(file.Path) + " names a place outside the project.", nil
		}
	}
	for _, file := range f.Files.Files {
		if file.Type != "blob" || path.Base(file.Path) != ".gitattributes" {
			continue
		}
		b, err := g.File(f.Repo, f.Commit, file.Path, 1<<20)
		if missing(err) || err == nil && strings.Contains(string(b), "export-") {
			return show(file.Path) + " makes downloads differ from the repository.", nil
		} else if err != nil {
			return "", err
		}
	}
	return "", nil
}
