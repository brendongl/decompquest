package main

import (
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

// Project is one entry of the public project list (built by the scanner).
type Project struct {
	ID           string  `json:"id"`
	Game         string  `json:"game"`
	Console      string  `json:"console"`
	Region       string  `json:"region"`
	Repo         string  `json:"repo"`                   // owner/name
	Branch       string  `json:"branch"`                 // default branch to work from
	LastActivity string  `json:"lastActivity,omitempty"` // GitHub last code push, not discussion activity
	Version      string  `json:"version"`
	Revision     string  `json:"revision,omitempty"` // required retail disc revision, when known
	Emoji        string  `json:"emoji"`
	Color        string  `json:"color"`
	AIPolicy     string  `json:"aiPolicy"` // "welcomes" | "assisted"
	AIEvidence   string  `json:"aiEvidence"`
	ProgressPct  float64 `json:"progressPct"`
	Template     string  `json:"template"` // "dtk" (decomp-toolkit template)
	Supported    bool    `json:"supported"`
	SupportNote  string  `json:"supportNote,omitempty"`
	Report       string  `json:"report"`  // path of objdiff report.json after a build
	OrigDir      string  `json:"origDir"` // where the extracted disc goes
	DolPath      string  `json:"dolPath"` // main.dol path inside the repo
	SHA1         string  `json:"sha1"`    // expected main.dol SHA-1
	Gate         string  `json:"gate"`    // optional project gate command
	Rules        string  `json:"rules"`   // contribution rules file
	Finished     bool    `json:"finished"`
	Pin          string  `json:"pin,omitempty"`    // build this exact commit: its build scripts were checked
	Review       string  `json:"review,omitempty"` // why a submitted project is not workable yet
}

//go:embed projects.json
var embeddedProjects []byte

var (
	projMu   sync.Mutex
	projects []Project
)

func loadProjects() {
	var ps []Project
	if b, err := fetchURL(registryURL); err == nil && json.Unmarshal(b, &ps) == nil && len(ps) > 0 {
		_ = os.WriteFile(filepath.Join(dataDir, "projects.json"), b, 0o644)
	} else if b, err := os.ReadFile(filepath.Join(dataDir, "projects.json")); err == nil && json.Unmarshal(b, &ps) == nil && len(ps) > 0 {
	} else {
		_ = json.Unmarshal(embeddedProjects, &ps)
	}
	// The list comes from the internet: keep only entries with safe ids, paths and colours.
	var ok []Project
	for _, p := range ps {
		if safeID.MatchString(p.ID) && safeRepo.MatchString(p.Repo) && !strings.Contains(p.Report+p.DolPath+p.OrigDir, "..") &&
			!filepath.IsAbs(p.Report) && !filepath.IsAbs(p.DolPath) && !filepath.IsAbs(p.OrigDir) {
			if p.Pin != "" && !fullCommit.MatchString(p.Pin) || p.Review != "" {
				p.Supported = false // never fall back to code nobody checked
			}
			if !safeColor.MatchString(p.Color) {
				p.Color = "#2980b9"
			}
			ok = append(ok, applyProjectRecipe(p))
		}
	}
	projMu.Lock()
	projects = ok
	projMu.Unlock()
}

var (
	safeID    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)
	safeRepo  = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	safeColor = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)
)

func allProjects() []Project {
	projMu.Lock()
	defer projMu.Unlock()
	return append([]Project(nil), projects...)
}

func projectByID(id string) (Project, bool) {
	for _, p := range allProjects() {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

func projectAvailable(p Project) bool {
	if r, ok := recipes.Lookup(p.Repo); ok && (!r.PolicyVerified || !r.HostSupported(runtime.GOOS, runtime.GOARCH) || (p.AIPolicy != "welcomes" && p.AIPolicy != "assisted")) {
		return false
	}
	if isDD(p) {
		if _, ok := ddRepos[strings.ToLower(p.Repo)]; !ok || !ddHostSupported() {
			return false
		}
	} else if p.Template != "" && p.Template != "dtk" {
		if r, ok := recipes.Lookup(p.Repo); !ok || r.ID != p.Template {
			return false
		}
	}
	return p.Supported && !noPin(p) && !p.Finished && p.ProgressPct < 99.995
}

// availableProjects are the ones this computer can work on right now.
func availableProjects() (out []Project) {
	for _, p := range allProjects() {
		if projectAvailable(p) {
			out = append(out, p)
		}
	}
	return out
}

// laterReason says in plain words why a project is not in the main list.
// It is empty for projects that work on this computer.
func laterReason(p Project) string {
	if projectAvailable(p) {
		return ""
	}
	if p.Finished || p.ProgressPct >= 99.995 {
		return "Already fully rebuilt"
	}
	if strings.HasPrefix(p.Review, "Being checked") || p.Supported && noPin(p) {
		return "Being checked before anybody's computer runs them"
	}
	if p.Review != "" && isDiscConsole(p) {
		return strings.TrimSuffix(tail(p.Review, 160), ".")
	}
	if p.AIPolicy != "welcomes" && p.AIPolicy != "assisted" {
		return "The team has not said whether AI help is welcome"
	}
	if r, ok := recipes.Lookup(p.Repo); ok || isDD(p) {
		if ok && !r.PolicyVerified {
			return "The team has not said whether AI help is welcome"
		}
		return "Only works on Linux computers for now"
	}
	if isDiscConsole(p) {
		return "Built in a way DecompQuest cannot follow yet"
	}
	return p.Console + " games DecompQuest cannot build yet"
}

func fetchURL(u string) ([]byte, error) {
	c := &http.Client{Timeout: 15 * time.Second}
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "SpareCycles")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

// ---------- folders ----------

func projDir(id string) string      { return filepath.Join(getConfig().WorkDir, "projects", id) }
func srcDir(id string) string       { return filepath.Join(projDir(id), "src") }
func manifestPath(id string) string { return filepath.Join(projDir(id), "manifest.json") }

// ---------- download the project's code (no git needed) ----------

func walkTracked(root string, f func(rel, abs string)) {
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if info.IsDir() {
			if rel == "build" || rel == "orig" || rel == ".git" || rel == ".sparecycles" || strings.HasSuffix(rel, "__pycache__") {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == "build.ninja" || rel == "objdiff.json" || rel == "compile_commands.json" || strings.HasSuffix(rel, ".pyc") || rel == ".ninja_log" || rel == ".ninja_deps" {
			return nil
		}
		f(rel, p)
		return nil
	})
}

func fileSHA1(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha1.New()
	io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil))
}

// ---------- the user's game file ----------

func ensureDTK(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if p := filepath.Join(toolsDir(), "bin", exe("dtk")); fileExists(p) {
		return p, nil
	}
	osn := map[string]string{"linux": "linux", "windows": "windows", "darwin": "macos"}[runtime.GOOS]
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if runtime.GOOS == "darwin" && arch == "aarch64" {
		arch = "arm64"
	}
	want := "dtk-" + osn + "-" + arch
	if runtime.GOOS == "windows" {
		want += ".exe"
	}
	if runtime.GOOS == "windows" && arch == "aarch64" {
		want = "dtk-windows-arm64.exe"
	}
	name, url, _ := latestAsset("encounter/decomp-toolkit", want)
	dst := filepath.Join(toolsDir(), "bin", exe("dtk"))
	if err := downloadContext(ctx, url, dst); err != nil {
		return "", fmt.Errorf("%s: %v", name, err)
	}
	_ = os.Chmod(dst, 0o755)
	return dst, nil
}

// ---------- build + report ----------

func runCaptured(cmd *exec.Cmd) (string, error) {
	var b strings.Builder
	err := runWithOutput(cmd, &b)
	return b.String(), err
}

func runWithOutput(cmd *exec.Cmd, output io.Writer) error {
	w := &limitedWriter{w: output, n: 200000}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		return err
	}
	afterStart(cmd)
	trackPID(cmd.Process.Pid, true)
	err := cmd.Wait()
	afterWait(cmd)
	trackPID(cmd.Process.Pid, false)
	return err
}

// pickTargets returns unmatched functions in units that already have source, best odds first
// (nearly matched and small), skipping ones we already tried too often.
func pickTargets(r *Report, src string, skip map[string]bool, n int) []FnInfo {
	var c []FnInfo
	for k, f := range r.Fns {
		if f.Match >= 100 || f.Source == "" || skip[k] || skip[f.Unit+"|"+f.Name] || f.Size == 0 {
			continue
		}
		if !fileExists(filepath.Join(src, filepath.FromSlash(f.Source))) {
			continue
		}
		c = append(c, f)
	}
	// A function at 99.9% or more usually has one difference left that people already failed to remove, such
	// as the order of the compiler's constants. Those wait until easier ones are done.
	effort := func(f FnInfo) float64 {
		if f.Match >= 99.9 {
			return 30 * float64(f.Size)
		}
		return (100 - f.Match) * float64(f.Size)
	}
	sort.SliceStable(c, func(i, j int) bool { return effort(c[i]) < effort(c[j]) })
	if len(c) > n {
		c = c[:n]
	}
	return c
}

// ---------- GitHub API ----------

func githubAPI(method, path string, body []byte, token string) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	}
	req, _ := http.NewRequest(method, githubAPIBase+"/"+path, rd)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "SpareCycles")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	c := &http.Client{Timeout: 60 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return b, fmt.Errorf("GitHub %s: %s", resp.Status, tail(string(b), 200))
	}
	return b, nil
}
