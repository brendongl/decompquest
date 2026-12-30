package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Some projects' build scripts stop unless exact Python packages are installed. Only these well-known ones are ever
// installed for a project: anything else it asks for is left to its own scripts, which then say what is missing.
var projectPackages = map[string]bool{"libclang": true, "pyyaml": true}

const maxPyproject = 64 << 10

// Use the app's Python 3.12 standard library in isolation, without importing
// anything from the project, site-packages or the user's Python environment.
const readDevGroup = `
import json, sys, tomllib
groups = tomllib.load(sys.stdin.buffer).get("dependency-groups")
dev = groups.get("dev") if isinstance(groups, dict) else None
print(json.dumps([s for s in dev if isinstance(s, str) and s.isascii() and "==" in s]
                 if isinstance(dev, list) else []))
`

var exactPin = regexp.MustCompile(`^[ \t]*([A-Za-z0-9_.-]+)[ \t]*==[ \t]*([0-9][A-Za-z0-9.]{0,63})[ \t]*$`)

func neededPackages(ctx context.Context, dir string) ([][2]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "pyproject.toml")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPyproject {
		return nil, fmt.Errorf("expected a regular pyproject.toml of at most 64 KB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPyproject+1))
	if err != nil || len(b) > maxPyproject {
		return nil, fmt.Errorf("could not read pyproject.toml within the 64 KB limit")
	}
	cmd := limitedCmd(ctx, toolsDir(), nil, venvBin("python"), "-I", "-S", "-B", "-c", readDevGroup)
	cmd.Stdin = bytes.NewReader(b)
	out, err := runCaptured(cmd)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var dev []string
	if err != nil || json.Unmarshal([]byte(out), &dev) != nil {
		return nil, fmt.Errorf("could not read the dev group in pyproject.toml")
	}
	var list [][2]string
	seen := map[string]string{}
	for _, entry := range dev {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := exactPin.FindStringSubmatch(entry)
		if p == nil {
			continue
		}
		name, version := strings.ToLower(p[1]), p[2]
		if !projectPackages[name] || seen[name] == version {
			continue
		}
		if seen[name] != "" {
			return nil, fmt.Errorf("pyproject.toml asks for two different versions of %s", name)
		}
		seen[name] = version
		list = append(list, [2]string{name, version})
	}
	return list, nil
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

// Keep the shared environment stable through configure and every Ninja step.
// A game waiting for another build can still be paused.
var pythonBuild = make(chan struct{}, 1)

func ensureProjectPackages(ctx context.Context, p Project, packages [][2]string) error {
	var missing []string
	for _, w := range packages {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !packageInstalled(w[0], w[1]) {
			missing = append(missing, w[0]+"=="+w[1])
		}
	}
	if len(missing) == 0 {
		return nil
	}
	// Ready-made packages only: building one would run its own setup code.
	args := append([]string{"pip", "install", "--python", venvBin("python"), "--only-binary", ":all:", "--no-deps"}, missing...)
	cache := filepath.Join(toolsDir(), "project-uv-cache")
	env := []string{"UV_CACHE_DIR=" + cache, "UV_NO_CONFIG=1"}
	key := "proj:" + p.ID
	cmd := limitedCmd(ctx, toolsDir(), env, filepath.Join(toolsDir(), "bin", exe("uv")), args...)
	out, err := runPackageInstall(cmd, key, cache, strings.Join(missing, ", "))
	if ctx.Err() != nil {
		setInstall(key, "Python package setup paused", nil, false)
		return ctx.Err()
	}
	if err != nil {
		setInstall(key, "Could not get Python packages", err, false)
		return fmt.Errorf("could not get the Python packages %s needs (%s). Check the internet connection. The app tries again by itself. Your game and saved work have not been changed: %v\n%s",
			p.Game, strings.Join(missing, ", "), err, tail(out, 800))
	}
	setInstall(key, "Python packages ready", nil, true)
	return nil
}

type packageLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *packageLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

// Only show sizes from uv's download announcements, never arbitrary output.
var wheelSize = regexp.MustCompile(`(?mi)^Downloading [a-z0-9_.-]+ \(([0-9.]{1,12} ?[kmg]?i?B)\)\r?$`)

// uv unpacks wheels as they arrive. Report the download sizes separately
// from cache growth because unpacked files can be larger than the download.
func runPackageInstall(cmd *exec.Cmd, key, cache, packages string) (string, error) {
	var log packageLog
	step := "Getting Python packages " + packages
	downloadProgress(key, step)(0, 0)
	before := dirSizeBytes(cache)
	done := make(chan error, 1)
	go func() { done <- runWithOutput(cmd, &log) }()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return log.text.String(), err
		case <-tick.C:
			log.mu.Lock()
			out := log.text.String()
			log.mu.Unlock()
			var sizes []string
			for _, m := range wheelSize.FindAllStringSubmatch(out, len(projectPackages)) {
				sizes = append(sizes, m[1])
			}
			label := step
			if len(sizes) > 0 {
				label += " (download " + strings.Join(sizes, " + ") + ")"
			}
			downloadProgress(key, label+", unpacked so far")(max(0, dirSizeBytes(cache)-before), 0)
		}
	}
}
