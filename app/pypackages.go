package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Some projects' build scripts stop unless exact Python packages are installed. Only these well-known ones are ever
// installed for a project: anything else it asks for is left to its own scripts, which then say what is missing.
var projectPackages = map[string]bool{"libclang": true, "pyyaml": true}

var (
	tomlComment = regexp.MustCompile(`(?m)#.*$`)
	devSection  = regexp.MustCompile(`(?ms)^\[dependency-groups\]\s*$(.*?)(^\[|\z)`)
	devList     = regexp.MustCompile(`(?ms)^dev\s*=\s*\[(.*?)\]\s*$`)
	exactPin    = regexp.MustCompile(`["']([A-Za-z0-9_.-]+)==([0-9][A-Za-z0-9.]*)["']`)
)

// neededPackages lists the exact packages in the `dev` group of a project's pyproject.toml that the app may install.
// That file is part of the build scripts a person approves, so its versions cannot change on their own.
func neededPackages(dir string) (list [][2]string) {
	b, err := os.ReadFile(filepath.Join(dir, "pyproject.toml"))
	if err != nil {
		return nil
	}
	section := devSection.FindStringSubmatch(tomlComment.ReplaceAllString(string(b), ""))
	if section == nil {
		return nil
	}
	dev := devList.FindStringSubmatch(section[1])
	if dev == nil {
		return nil
	}
	for _, p := range exactPin.FindAllStringSubmatch(dev[1], -1) {
		if name := strings.ToLower(p[1]); projectPackages[name] {
			list = append(list, [2]string{name, p[2]})
		}
	}
	return list
}

// packageInstalled looks for the record every installed package leaves beside its files.
func packageInstalled(name, version string) bool {
	venv := filepath.Join(toolsDir(), "venv")
	for _, pattern := range []string{filepath.Join(venv, "lib", "python3*", "site-packages", "*.dist-info"), filepath.Join(venv, "Lib", "site-packages", "*.dist-info")} {
		found, _ := filepath.Glob(pattern)
		for _, f := range found {
			if strings.EqualFold(filepath.Base(f), name+"-"+version+".dist-info") {
				return true
			}
		}
	}
	return false
}

// ensureProjectPackages installs what a project's checked build scripts ask for, once, into the app's own Python.
func ensureProjectPackages(ctx context.Context, p Project, dir string) error {
	toolsMu.Lock()
	defer toolsMu.Unlock()
	var missing []string
	for _, w := range neededPackages(dir) {
		if !packageInstalled(w[0], w[1]) {
			missing = append(missing, w[0]+"=="+w[1])
		}
	}
	if len(missing) == 0 {
		return nil
	}
	// Ready-made packages only: building one would run its own setup code.
	args := append([]string{"pip", "install", "--python", venvBin("python"), "--only-binary", ":all:", "--no-deps"}, missing...)
	env := []string{"UV_CACHE_DIR=" + filepath.Join(toolsDir(), "uv-cache")}
	out, err := runCaptured(limitedCmd(ctx, "", env, filepath.Join(toolsDir(), "bin", exe("uv")), args...))
	if err != nil {
		return fmt.Errorf("could not get the Python packages %s needs (%s). Check the internet connection; the app tries again by itself. Your game and saved work have not been changed: %v\n%s",
			p.Game, strings.Join(missing, ", "), err, tail(out, 800))
	}
	return nil
}
