package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

var adapterAsmRe = regexp.MustCompile(`(?i)\b(?:INCLUDE_ASM|INCLUDE_RODATA|GLOBAL_ASM)\b`)

func applyProjectRecipe(p Project) Project {
	if dd, ok := ddApply(p); ok {
		return dd
	}
	if r, ok := recipes.Lookup(p.Repo); ok {
		p.Template, p.Console, p.Version, p.Region = r.ID, r.Console, r.Version, r.Region
		p.DolPath, p.SHA1, p.OrigDir, p.Report = r.Input, r.InputSHA1, filepath.ToSlash(filepath.Dir(r.Input)), r.Report
		policyAllowed := p.AIPolicy == "welcomes" || p.AIPolicy == "assisted"
		p.Supported = policyAllowed && r.PolicyVerified && r.HostSupported(runtime.GOOS, runtime.GOARCH)
		p.SupportNote = "Linux x86-64 / Docker adapter. Your own game file and a passing clean build are required before AI work starts."
		if !p.Supported {
			p.SupportNote = "This game's original compiler needs Linux x86-64. Use DecompQuest's x86-64 Docker build; this computer cannot run that compiler natively."
		}
		if !r.PolicyVerified || !policyAllowed {
			p.SupportNote = "Build adapter prepared, but this repository's permission for AI contributions is not confirmed. A link to somebody else's AI fork is not permission to send work here."
		}
	}
	return p
}

func adapterSourceAllowed(p Project, rel string) bool {
	if offLimits(p, rel) {
		return false
	}
	if r, ok := recipes.Lookup(p.Repo); ok {
		// These maintainers accept source changes, not generated headers, build
		// configuration, original assembly, or tooling changes.
		if !strings.HasPrefix(rel, "src/") || strings.ContainsAny(rel, "\\:\x00") || filepath.ToSlash(filepath.Clean(rel)) != rel {
			return false
		}
		if r.ID == "n64-gex" {
			return filepath.Ext(rel) == ".c"
		}
		switch filepath.Ext(rel) {
		case ".c", ".cp", ".cpp", ".cc":
			return true
		}
		return false
	}
	return allowedSource(rel)
}

func adapterSourcePolicy(oldPath, newPath string) error {
	old, _ := os.ReadFile(oldPath)
	updated, err := os.ReadFile(newPath)
	if err != nil {
		return err
	}
	before, after := string(adapterSourceText(old)), string(adapterSourceText(updated))
	directives := func(text string) string {
		var lines []string
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") || strings.Contains(line, "%:") || strings.Contains(line, "??") {
				lines = append(lines, line)
			}
		}
		return strings.Join(lines, "\n")
	}
	if directives(before) != directives(after) {
		return fmt.Errorf("changed preprocessor rules instead of only replacing a function's source")
	}
	// Normalize C comments and line splices before checking so spelling an
	// assembly macro across lines cannot disguise it from the verifier.
	counts := map[string]int{}
	for _, line := range strings.Split(before, "\n") {
		counts[strings.TrimSpace(line)]++
	}
	for _, line := range strings.Split(after, "\n") {
		line = strings.TrimSpace(line)
		if counts[line] > 0 {
			counts[line]--
			continue
		}
		if asmRe.MatchString(line) || adapterAsmRe.MatchString(line) {
			return fmt.Errorf("added assembly instead of C or C++ source")
		}
	}
	return nil
}

func walkProjectTracked(p Project, root string, visit func(string, string)) {
	r, adapted := recipes.Lookup(p.Repo)
	walkTracked(root, func(rel, abs string) {
		if adapted && (r.Generated(rel) || rel == r.Input || rel == r.Output) {
			return
		}
		visit(rel, abs)
	})
}

func adapterPython(p Project) string {
	if r, ok := recipes.Lookup(p.Repo); ok {
		return filepath.Join(toolsDir(), "adapters", r.ID, "venv", "bin", "python")
	}
	return venvBin("python")
}

func adapterEnv(p Project) []string {
	env := []string{"PYTHONDONTWRITEBYTECODE=1", fmt.Sprintf("RAYON_NUM_THREADS=%d", currentLimits().Cores)}
	if _, ok := recipes.Lookup(p.Repo); ok {
		path := strings.TrimPrefix(toolEnv()[0], "PATH=")
		env = append(env, "PATH="+filepath.Dir(adapterPython(p))+string(os.PathListSeparator)+path)
	}
	return env
}

// projectPackages: exact Python packages without which a project's build scripts stop at once. The versions are written
// here on purpose, never read from the project, so nothing a project changes can install something. Every game shares
// one Python, so a package must have the same version in every entry.
var projectPackages = map[string][]string{
	"sh1ftmaker/fsa": {"libclang==18.1.1", "PyYAML==6.0.5"},
}

// ensureProjectPackages puts them into the app's own Python once. The caller holds toolsMu.
func ensureProjectPackages(ctx context.Context, p Project) error {
	packages := projectPackages[strings.ToLower(p.Repo)]
	if len(packages) == 0 {
		return nil
	}
	stamp := filepath.Join(toolsDir(), "venv", "decompquest-"+p.ID+".json") // goes away with the Python it describes
	want, _ := json.Marshal(packages)
	if got, err := os.ReadFile(stamp); err == nil && string(got) == string(want) {
		return nil
	}
	uv, err := ensureUV()
	if err != nil {
		return fmt.Errorf("could not get the Python package installer for %s. Your game and saved work are unchanged. Check your internet connection. The app will retry automatically. (%w)", p.Game, err)
	}
	setupProgress("proj:"+p.ID, "Getting Python packages for "+p.Game+", one time only (about 27 MB)")
	// Ready-made packages only: building one would run its own setup code.
	args := append([]string{"--no-config", "pip", "install", "--python", venvBin("python"), "--only-binary", ":all:", "--no-deps"}, packages...)
	cmd := limitedCmd(ctx, toolsDir(), nil, uv, args...)
	cmd.Env = buildUVEnv(cmd.Env)
	out, err := runCaptured(cmd)
	if err != nil {
		return fmt.Errorf("could not get the Python packages %s needs (%s). Check the internet connection; the app tries again by itself. Your game and saved work have not been changed: %w\n%s",
			p.Game, strings.Join(packages, ", "), err, tail(out, 800))
	}
	return os.WriteFile(stamp, want, 0600)
}

func ensureProjectTools(ctx context.Context, p Project) error {
	toolsMu.Lock()
	defer toolsMu.Unlock()
	if err := ensureBuildTools(); err != nil {
		return err
	}
	return ensureAdapterTools(ctx, p)
}

func ensureAdapterTools(ctx context.Context, p Project) error {
	r, ok := recipes.Lookup(p.Repo)
	if !ok {
		return ensureProjectPackages(ctx, p)
	}
	if !r.PolicyVerified || (p.AIPolicy != "welcomes" && p.AIPolicy != "assisted") {
		return fmt.Errorf("this repository has not confirmed that it accepts AI-assisted contributions; no worker was started")
	}
	if !r.HostSupported(runtime.GOOS, runtime.GOARCH) {
		return fmt.Errorf("%s needs the Linux x86-64 Docker build; its original compiler cannot run on this computer", p.Game)
	}
	if r.ID == "n64-gex" {
		for _, tool := range []string{"make", "cpp", "mips-linux-gnu-as", "mips-linux-gnu-ld", "mips-linux-gnu-objcopy"} {
			if _, err := exec.LookPath(tool); err != nil {
				return fmt.Errorf("the N64 build needs %s, which is not installed. The DecompQuest x86-64 Docker image includes it. Your game and saved work have not been changed", tool)
			}
		}
	}
	packages := []string{"splat64[mips]==0.50.0", "spimdisasm==1.42.4", "rabbitizer==1.16.2", "ninja==1.13.2"}
	if r.ID == "n64-gex" {
		packages = gex64Requirements
	}
	root := filepath.Dir(filepath.Dir(adapterPython(p)))
	stamp := filepath.Join(root, "decompquest-requirements.json")
	want, _ := json.Marshal(packages)
	if got, err := os.ReadFile(stamp); err == nil && string(got) == string(want) && fileExists(adapterPython(p)) {
		return nil
	}
	uv := filepath.Join(toolsDir(), "bin", exe("uv"))
	steps := [][]string{{uv, "venv", "--python", venvBin("python"), root}, append([]string{uv, "pip", "install", "--python", adapterPython(p)}, packages...)}
	for _, args := range steps {
		out, err := runCaptured(limitedCmd(ctx, "", adapterEnv(p), args[0], args[1:]...))
		if err != nil {
			return fmt.Errorf("could not prepare %s build tools: %w\n%s", p.Console, err, tail(out, 800))
		}
	}
	return os.WriteFile(stamp, want, 0600)
}

func adapterSteps(p Project, full bool) ([][]string, error) {
	py, jobs := adapterPython(p), currentLimits().Cores
	if r, ok := recipes.Lookup(p.Repo); ok {
		if p.Template != r.ID || p.DolPath != r.Input || p.SHA1 != r.InputSHA1 || p.Report != r.Report {
			return nil, fmt.Errorf("this project's build settings do not match the reviewed adapter; refresh the game list before continuing")
		}
		switch r.ID {
		case "ps2-stretch-panic":
			return stretchPanicBuildSteps(py, jobs, full), nil
		case "n64-gex":
			return gex64BuildSteps(py, jobs, full), nil
		}
	}
	if p.Template != "" && p.Template != "dtk" {
		return nil, fmt.Errorf("this application does not contain the project's build adapter; update DecompQuest")
	}
	steps := [][]string{{py, "-B", "configure.py"}}
	if full {
		steps = append(steps, []string{venvBin("ninja"), "-j", fmt.Sprint(jobs)})
	}
	if p.Report != "" {
		steps = append(steps, []string{venvBin("ninja"), "-j", fmt.Sprint(jobs), filepath.ToSlash(p.Report)})
	} else if !full {
		steps = append(steps, []string{venvBin("ninja"), "-j", fmt.Sprint(jobs)})
	}
	return steps, nil
}

func verifyAdapterOutput(ctx context.Context, p Project, dir string) error {
	r, ok := recipes.Lookup(p.Repo)
	if !ok {
		return nil
	}
	// Independent of the project's success message, report, .ok stamp and exit
	// code. A report cannot claim completion without the exact rebuilt artifact.
	for path, want := range map[string]string{r.Input: r.InputSHA1, r.Output: r.OutputSHA1} {
		got, err := hashImport(ctx, filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil || !strings.EqualFold(got, want) {
			return fmt.Errorf("the rebuilt game did not pass the exact-byte check (%s); nothing was accepted or submitted", path)
		}
	}
	return nil
}

func clearAdapterOutput(dir string, r recipes.Recipe) error {
	paths := []string{r.Output}
	if r.ID == "ps2-stretch-panic" {
		// Ninja declares the stamp, not the loaded image side-effect. Remove
		// both so a repeated full check must regenerate the independently hashed image.
		paths = append(paths, "build/SLUS_201.82.ok")
	}
	for _, rel := range paths {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
