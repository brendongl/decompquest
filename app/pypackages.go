package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Some projects' build scripts stop unless exact Python packages are installed. Only these well-known ones are ever
// installed for a project: anything else it asks for is left to its own scripts, which then say what is missing.
var projectPackages = map[string]string{"libclang": "clang.cindex", "pyyaml": "yaml"}

const maxPyproject = 64 << 10

// Safe to show on the dashboard and in a confined check. Never include tool output.
type packageSetupError string

func (e packageSetupError) Error() string { return string(e) }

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

func neededPackages(ctx context.Context, dir string, manifest map[string]string) ([][2]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	const file = "pyproject.toml"
	want, declared := manifest[file]
	path := filepath.Join(dir, file)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && !declared {
		return nil, nil
	}
	if !declared || os.IsNotExist(err) {
		return nil, fmt.Errorf("pyproject.toml does not match the checked project")
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPyproject {
		return nil, fmt.Errorf("expected a regular pyproject.toml of at most 64 KB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("could not open pyproject.toml")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPyproject+1))
	if err != nil || len(b) > maxPyproject {
		return nil, fmt.Errorf("could not read pyproject.toml within the 64 KB limit")
	}
	// Compare the exact buffer sent to the parser with the download manifest.
	if fmt.Sprintf("%x", sha1.Sum(b)) != want {
		return nil, fmt.Errorf("pyproject.toml does not match the checked project")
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
		if projectPackages[name] == "" || seen[name] == version {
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

// Check the active environment, including recorded files loaded lazily (libclang).
// Run away from the project with user packages and PYTHONPATH disabled.
const checkPackage = `
import csv, sys
from importlib import import_module, metadata
from pathlib import Path
name, version, module, venv = sys.argv[1:]
root = Path(venv).resolve()
dist = metadata.distribution(name)
if Path(sys.prefix).resolve() != root or dist.name.lower() != name or dist.version != version:
    sys.exit(1)
# Some Python versions omit missing files from dist.files. Read the wheel's list directly.
record = dist.read_text("RECORD")
if not record:
    sys.exit(1)
files = set()
for entry, _, size in csv.reader(record.splitlines()):
    if entry.endswith(".pyc"):
        continue
    path = dist.locate_file(entry).resolve()
    if not path.is_relative_to(root) or not path.is_file() or (size and path.stat().st_size != int(size)):
        sys.exit(1)
    files.add(path)
if Path(import_module(module).__file__).resolve() not in files:
    sys.exit(1)
`

func packageInstalled(ctx context.Context, name, version string) bool {
	cmd := limitedCmd(ctx, toolsDir(), nil, venvBin("python"), "-I", "-B", "-c", checkPackage,
		name, version, projectPackages[name], filepath.Join(toolsDir(), "venv"))
	_, err := runCaptured(cmd)
	return err == nil
}

// Keep the shared environment stable through configure and every Ninja step.
// A game waiting for another build can still be paused.
var pythonBuild = make(chan struct{}, 1)

func missingPackages(ctx context.Context, packages [][2]string) []string {
	var missing []string
	for _, w := range packages {
		if ctx.Err() != nil {
			break
		}
		if !packageInstalled(ctx, w[0], w[1]) {
			missing = append(missing, w[0]+"=="+w[1])
		}
	}
	return missing
}

func ensureProjectPackages(ctx context.Context, p Project, packages [][2]string) error {
	missing := missingPackages(ctx, packages)
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	// Force replacement even if uv sees the right version in incomplete metadata.
	// Ready-made packages only: building one would run its own setup code.
	args := append([]string{"pip", "install", "--python", venvBin("python"), "--only-binary", ":all:", "--no-deps", "--reinstall"}, missing...)
	cache := filepath.Join(toolsDir(), "project-uv-cache")
	key := "proj:" + p.ID
	cmd := limitedCmd(ctx, toolsDir(), nil, filepath.Join(toolsDir(), "bin", exe("uv")), args...)
	// --no-config alone still accepts destination, requirement and index overrides.
	cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		return strings.HasPrefix(name, "UV_") || strings.HasPrefix(name, "PIP_") ||
			strings.HasPrefix(name, "PYTHON") || name == "VIRTUAL_ENV" || name == "CONDA_PREFIX"
	})
	cmd.Env = append(cmd.Env, "UV_CACHE_DIR="+cache, "UV_NO_CONFIG=1")
	if runPackageInstall(cmd, key, cache, strings.Join(missing, ", ")) == nil {
		missing = missingPackages(ctx, packages)
	}
	if ctx.Err() != nil {
		setInstall(key, "Python package setup paused", nil, false)
		return ctx.Err()
	}
	if len(missing) != 0 {
		reason := packageSetupError(fmt.Sprintf("DecompQuest could not set up the Python packages %s needs (%s). If you are offline, reconnect. Check free disk space. The app will retry in one minute. Your game and saved work have not been changed.",
			p.Game, strings.Join(missing, ", ")))
		setInstall(key, "Could not get Python packages", reason, false)
		return reason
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
func runPackageInstall(cmd *exec.Cmd, key, cache, packages string) error {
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
			return err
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
