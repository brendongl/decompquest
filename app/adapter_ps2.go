package main

// Stretch Panic's public PS2 build is a configure/Ninja build, but it is not
// the GameCube/Wii DTK template. In particular, it has no Matching flag to
// flip: a successful full build checks the linked ELF's entire loaded image.

import (
	"path"
	"sort"
	"strconv"
	"strings"
)

// stretchPanicBuildSteps uses the app's own Ninja, never an executable named
// by the downloaded catalogue. full=false produces a current comparison for
// unfinished work; accepting work requires a separate full=true run.
func stretchPanicBuildSteps(python string, jobs int, full bool) [][]string {
	if jobs < 1 {
		jobs = 1
	}
	ninja := venvBin("ninja")
	steps := [][]string{{python, "-B", "configure.py", "--version", "us"}}
	if full {
		steps = append(steps, []string{ninja, "-j", strconv.Itoa(jobs)})
	}
	return append(steps, []string{ninja, "-j", strconv.Itoa(jobs), "build/report.json"})
}

// stretchPanicSourceAllowed implements upstream's src-only contribution
// boundary. Shared headers, symbol maps and other generated files may not be
// accepted from the agent even though some other adapters allow them.
func stretchPanicSourceAllowed(rel string) bool {
	if !stretchPanicCleanRelativePath(rel) || !strings.HasPrefix(rel, "src/") {
		return false
	}
	switch path.Ext(rel) {
	case ".c", ".cp", ".cpp", ".cc":
		return true
	default:
		return false
	}
}

// stretchPanicLintSteps returns argument arrays, not shell commands. Callers
// must reject disallowed modifications before this step; filtering here is
// not permission to accept skipped files. Removed files cannot be linted.
func stretchPanicLintSteps(python string, files []string) [][]string {
	seen := make(map[string]bool)
	var sources []string
	for _, file := range files {
		if stretchPanicSourceAllowed(file) && !seen[file] {
			seen[file] = true
			sources = append(sources, file)
		}
	}
	sort.Strings(sources)
	var steps [][]string
	for _, file := range sources {
		steps = append(steps, []string{python, "-B", "tools/lint_c.py", file})
	}
	return steps
}

// stretchPanicGeneratedPath identifies only build-derived directories and
// downloaded tools that do not belong in candidate source deltas. This is NOT
// a verification trust decision: target assembly and tools in the verifier
// must be generated/acquired independently of the agent's working copy.
// Auto-symbol config files are deliberately NOT excluded: upstream tracks
// them, so the app must restore or compare them to its protected baseline.
func stretchPanicGeneratedPath(rel string) bool {
	if !stretchPanicCleanRelativePath(rel) {
		return false
	}
	for _, dir := range []string{"asm", "tools/binutils", "tools/compilers", "tools/mwccgap"} {
		if rel == dir || strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	return rel == "tools/wibo" || rel == "tools/objdiff-cli"
}

func stretchPanicCleanRelativePath(rel string) bool {
	return rel != "" && rel != "." && rel != ".." &&
		!strings.ContainsAny(rel, "\\:\x00\r\n") &&
		!strings.HasPrefix(rel, "/") && !strings.HasPrefix(rel, "../") &&
		path.Clean(rel) == rel
}
