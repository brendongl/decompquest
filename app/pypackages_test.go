package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNeededPackagesAreExactAndKnown(t *testing.T) {
	packageTestPython(t)
	ctx := context.Background()
	for name, c := range map[string]struct {
		text string
		want [][2]string
	}{
		"list with comments": {"[project]\nrequires-python = \">=3.12\"\n\n[dependency-groups]\n# pins\ndev = [\n    \"libclang==18.1.1\", # why\n    \"PyYAML==6.0.5\",    # [x]\n]\ndonor = [\"libclang==1.0\"]\n",
			[][2]string{{"libclang", "18.1.1"}, {"pyyaml", "6.0.5"}}},
		"one line, Windows line ends":   {"[dependency-groups]\r\ndev = ['PyYAML==6.0.5']\r\n", [][2]string{{"pyyaml", "6.0.5"}}},
		"unknown, inexact, elsewhere":   {"[dependency-groups]\ndev = [\n \"splat64[mips]==1.0\",\n \"libclang>=18\",\n \"evil==1\",\n # \"libclang==1\",\n \"libclang @ https://example.com/a.whl\",\n]\n", nil},
		"another section":               {"[tool.x]\ndev = [\"libclang==18.1.1\"]\n[dependency-groups]\nother = []\n[tool.y]\ndev = [\"libclang==18.1.1\"]\n", nil},
		"url fragment":                  {"[dependency-groups]\ndev = ['tool @ https://example.org/tool.zip#subdirectory=src']\ndocs = ['PyYAML==6.0.5']\n", nil},
		"example in description":        {"[project]\ndescription = \"\"\"\n[dependency-groups]\ndev = ['libclang==1']\n\"\"\"\n", nil},
		"indented, direct strings only": {" [dependency-groups]\n  dev = [{include-group='PyYAML==2'}, ['libclang==1'], ' PyYAML == 6.0.5 ']\n", [][2]string{{"pyyaml", "6.0.5"}}},
		"duplicates":                    {"[dependency-groups]\ndev = [" + strings.Repeat("'PyYAML==6', 'pyyaml == 6',", 2000) + "]", [][2]string{{"pyyaml", "6"}}},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := neededPackages(ctx, dir); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v (%v), want %v", name, got, err, c.want)
		}
	}
	if got, err := neededPackages(ctx, t.TempDir()); err != nil || got != nil {
		t.Errorf("no pyproject.toml: %v (%v)", got, err)
	}
}

func packageTestPython(t *testing.T) {
	t.Helper()
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	if out, err := exec.Command(python, "-I", "-B", "-m", "venv", "--without-pip", filepath.Join(toolsDir(), "venv")).CombinedOutput(); err != nil {
		t.Fatalf("test Python: %v %s", err, out)
	}
}

func TestPackageDeclarationsAreBounded(t *testing.T) {
	packageTestPython(t)
	dir := t.TempDir()
	for name, text := range map[string]string{
		"conflict": "[dependency-groups]\ndev = ['libclang==1', 'LIBCLANG == 2']",
		"oversize": "[dependency-groups]\ndev = ['PyYAML==1']\n#" + strings.Repeat("x", maxPyproject),
		"invalid":  "[dependency-groups]\ndev = ['libclang==1'",
	} {
		if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := neededPackages(context.Background(), dir); err == nil || got != nil {
			t.Errorf("%s: %v (%v)", name, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := neededPackages(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// Run a copy of this test executable as uv or Ninja, including on Windows.
// The parser and configure.py run under a real, empty Python environment.
func TestMain(m *testing.M) {
	root := os.Getenv("DQ_PACKAGE_TEST")
	if root != "" {
		dataDir = root
		switch os.Args[0] {
		case filepath.Join(toolsDir(), "bin", exe("uv")), venvBin("ninja"):
			if err := packageTestTool(root); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func packageTestTool(root string) error {
	wait := func(path string) {
		for fileExists(path) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	site := os.Getenv("DQ_PACKAGE_SITE")
	if os.Args[0] == venvBin("ninja") {
		if fileExists("hold-ninja") {
			if err := os.WriteFile("in-ninja", nil, 0600); err != nil {
				return err
			}
			wait("hold-ninja")
		}
		if version, err := os.ReadFile("expected"); err == nil && !fileExists(filepath.Join(site, "pyyaml-"+string(version)+".dist-info")) {
			return fmt.Errorf("Ninja lost PyYAML %s", version)
		}
		return nil
	}
	if fileExists(filepath.Join(root, "offline")) {
		return errors.New("offline")
	}
	log, err := os.OpenFile(filepath.Join(root, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	fmt.Fprintln(log, strings.Join(os.Args[1:], " "))
	log.Close()
	if hold := filepath.Join(root, "hold-download"); fileExists(hold) {
		fmt.Fprintln(os.Stderr, "private log line\nDownloading pyyaml (1.5MiB)")
		cache := os.Getenv("UV_CACHE_DIR")
		if err := os.MkdirAll(cache, 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(cache, "partial"), make([]byte, 2<<20), 0600); err != nil {
			return err
		}
		wait(hold)
	}
	version := strings.TrimPrefix(os.Args[len(os.Args)-1], "pyyaml==")
	for _, old := range []string{"1", "2"} {
		if err := os.Remove(filepath.Join(site, "pyyaml-"+old+".dist-info")); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.MkdirAll(filepath.Join(site, "pyyaml-"+version+".dist-info"), 0755)
}

func packageTestTools(t *testing.T) string {
	t.Helper()
	packageTestPython(t)
	site := filepath.Join(toolsDir(), "venv", "lib", "python3.12", "site-packages")
	if runtime.GOOS == "windows" {
		site = filepath.Join(toolsDir(), "venv", "Lib", "site-packages")
	}
	t.Setenv("DQ_PACKAGE_TEST", dataDir)
	t.Setenv("DQ_PACKAGE_SITE", site)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{venvBin("ninja"), filepath.Join(toolsDir(), "bin", exe("uv"))} {
		if err := os.MkdirAll(filepath.Dir(tool), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(self, tool); err != nil {
			if err := copyFile(self, tool); err != nil {
				t.Fatal(err)
			}
		}
	}
	return site
}

func packageTestWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func packageTestProject(t *testing.T, id, pins string) Project {
	t.Helper()
	dir := baseDir(id)
	packageTestWrite(t, filepath.Join(dir, "pyproject.toml"), "[dependency-groups]\ndev = ["+pins+"]\n")
	packageTestWrite(t, manifestPath(id), `{"__commit":"`+testPin+`"}`)
	packageTestWrite(t, filepath.Join(dir, "configure.py"), `
import os, pathlib
with (pathlib.Path(os.environ["DQ_PACKAGE_TEST"]) / "calls").open("a", newline="") as log:
    log.write("build\n")
if pathlib.Path("expected").exists():
    version = pathlib.Path("expected").read_text()
    assert (pathlib.Path(os.environ["DQ_PACKAGE_SITE"]) / ("pyyaml-" + version + ".dist-info")).is_dir()
`)
	return Project{ID: id, Game: "Quest", Repo: "them/game", Branch: "main", Pin: testPin, Report: "report.json"}
}

func TestProjectPackagesAreInstalledOnceBeforeTheBuild(t *testing.T) {
	site := packageTestTools(t)
	p := packageTestProject(t, "game", `"libclang==18.1.1", "PyYAML==6.0.5"`)
	log, dir := filepath.Join(dataDir, "calls"), baseDir(p.ID)
	offline := filepath.Join(dataDir, "offline")
	packageTestWrite(t, offline, "")
	if err := buildIn(context.Background(), p, dir, false, nil); err == nil || !strings.Contains(err.Error(), "offline") || !strings.Contains(err.Error(), "libclang==18.1.1, pyyaml==6.0.5") || !strings.Contains(err.Error(), "have not been changed") {
		t.Fatalf("failed install: %v", err)
	}
	if fileExists(log) {
		t.Fatal("the project's script ran without its packages")
	}

	if err := os.Remove(offline); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(site, "libclang-18.1.1.dist-info"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := buildIn(context.Background(), p, dir, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(log)
	want := "pip install --python " + venvBin("python") + " --only-binary :all: --no-deps pyyaml==6.0.5\nbuild\nbuild\n"
	if string(b) != want {
		t.Errorf("calls:\n%s\nwant:\n%s", b, want)
	}
}

func TestOverlappingPythonBuildsAndDownloadProgress(t *testing.T) {
	packageTestTools(t)
	first := packageTestProject(t, "first", "'PyYAML==1'")
	second := packageTestProject(t, "second", "'PyYAML==2'")
	packageTestWrite(t, filepath.Join(baseDir(first.ID), "expected"), "1")
	packageTestWrite(t, filepath.Join(baseDir(second.ID), "expected"), "2")
	download := filepath.Join(dataDir, "hold-download")
	ninja := filepath.Join(baseDir(first.ID), "hold-ninja")
	packageTestWrite(t, download, "")
	packageTestWrite(t, ninja, "")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := func(ctx context.Context, p Project) <-chan error {
		setLiveFor(p.ID, "setup", "Preparing")
		result := make(chan error, 1)
		go func() {
			result <- buildIn(ctx, p, baseDir(p.ID), false, nil)
			close(result)
		}()
		t.Cleanup(func() { <-result })
		return result
	}
	wait := func(what string, result <-chan error, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case err := <-result:
				t.Fatalf("build ended before %s: %v", what, err)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", what)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	one := start(ctx, first)
	wait("visible package download", one, func() bool {
		s := getInstall("proj:first")
		stMu.Lock()
		defer stMu.Unlock()
		return !s.Done && s.GotBytes == 2<<20 && strings.Contains(s.Step, "Python packages") &&
			strings.Contains(s.Step, "1.5MiB") && strings.Contains(s.Step, "2.0 MB") &&
			!strings.Contains(s.Step, "private") && live.Reason == s.Step
	})
	if err := os.Remove(download); err != nil {
		t.Fatal(err)
	}
	wait("first Ninja", one, func() bool { return fileExists(filepath.Join(baseDir(first.ID), "in-ninja")) })
	waiting := func() bool {
		stMu.Lock()
		defer stMu.Unlock()
		return strings.Contains(lives[second.ID].Reason, "Waiting to use")
	}
	paused, pause := context.WithCancel(ctx)
	defer pause()
	blocked := start(paused, second)
	wait("second game waiting for Python", blocked, waiting)
	pause()
	if err := <-blocked; !errors.Is(err, context.Canceled) {
		t.Fatalf("pause while waiting: %v", err)
	}
	two := start(ctx, second)
	wait("resumed game waiting for Python", two, waiting)
	if !packageInstalled("pyyaml", "1") || packageInstalled("pyyaml", "2") {
		t.Fatal("first game lost its package during Ninja")
	}
	if err := os.Remove(ninja); err != nil {
		t.Fatal(err)
	}
	for _, result := range []<-chan error{one, two} {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	if !packageInstalled("pyyaml", "2") || packageInstalled("pyyaml", "1") {
		t.Fatal("second game did not install its own version")
	}
}
