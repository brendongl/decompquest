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
		manifest := map[string]string{"pyproject.toml": sha1Hex([]byte(c.text))}
		if got, err := neededPackages(ctx, dir, manifest); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v (%v), want %v", name, got, err, c.want)
		}
	}
	if got, err := neededPackages(ctx, t.TempDir(), nil); err != nil || got != nil {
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
		manifest := map[string]string{"pyproject.toml": sha1Hex([]byte(text))}
		if got, err := neededPackages(context.Background(), dir, manifest); err == nil || got != nil {
			t.Errorf("%s: %v (%v)", name, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := neededPackages(ctx, dir, nil); !errors.Is(err, context.Canceled) {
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
	if os.Getenv("UV_NO_CONFIG") != "1" || os.Getenv("UV_CACHE_DIR") != filepath.Join(toolsDir(), "project-uv-cache") {
		return errors.New("missing app uv settings")
	}
	for _, name := range []string{"UV_TARGET", "UV_INDEX_URL", "UV_FIND_LINKS", "UV_CONSTRAINT", "uv_prefix", "PIP_INDEX_URL", "VIRTUAL_ENV"} {
		if _, exists := os.LookupEnv(name); exists {
			return fmt.Errorf("inherited %s", name)
		}
	}
	if fileExists(filepath.Join(root, "offline")) {
		if err := os.WriteFile(filepath.Join(root, "offline-attempt"), nil, 0600); err != nil {
			return err
		}
		return errors.New("offline private-installer-diagnostic")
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
	}
	for _, arg := range os.Args[1:] {
		name, version, pin := strings.Cut(arg, "==")
		if !pin {
			continue
		}
		module := map[string]string{"pyyaml": "yaml/__init__.py", "libclang": "clang/cindex.py"}[name]
		if module == "" || !exactPin.MatchString(arg) {
			return fmt.Errorf("unexpected package %q", arg)
		}
		for _, old := range []string{"1", "2"} {
			if err := os.RemoveAll(filepath.Join(site, name+"-"+old+".dist-info")); err != nil {
				return err
			}
		}
		info := name + "-" + version + ".dist-info"
		if err := os.MkdirAll(filepath.Join(site, info), 0755); err != nil {
			return err
		}
		wait(filepath.Join(root, "hold-download"))
		if fileExists(filepath.Join(root, "incomplete")) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(site, module)), 0755); err != nil {
			return err
		}
		for path, text := range map[string]string{
			info + "/METADATA": "Name: " + name + "\nVersion: " + version + "\n",
			info + "/RECORD":   module + ",,\n" + info + "/METADATA,,\n" + info + "/RECORD,,\n",
			module:             "version = '" + version + "'\n",
		} {
			if err := os.WriteFile(filepath.Join(site, path), []byte(text), 0600); err != nil {
				return err
			}
		}
	}
	return nil
}

func packageTestTools(t *testing.T) string {
	t.Helper()
	packageTestPython(t)
	out, err := exec.Command(venvBin("python"), "-I", "-B", "-c", "import sysconfig; print(sysconfig.get_path('purelib'))").Output()
	if err != nil {
		t.Fatal(err)
	}
	site := strings.TrimSpace(string(out))
	if runtime.GOOS == "windows" {
		packageTestWrite(t, filepath.Join(site, "certifi", "cacert.pem"), "")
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
	packageTestWrite(t, manifestPath(id), `{"__commit":"`+testPin+`","pyproject.toml":"`+fileSHA1(filepath.Join(dir, "pyproject.toml"))+`"}`)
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
	for _, name := range []string{"UV_TARGET", "UV_INDEX_URL", "UV_FIND_LINKS", "UV_CONSTRAINT", "uv_prefix", "PIP_INDEX_URL", "VIRTUAL_ENV", "UV_NO_CONFIG", "UV_CACHE_DIR"} {
		t.Setenv(name, "conflict")
	}
	p := packageTestProject(t, "game", `"libclang==18.1.1", "PyYAML==6.0.5"`)
	log, dir := filepath.Join(dataDir, "calls"), baseDir(p.ID)
	offline := filepath.Join(dataDir, "offline")
	packageTestWrite(t, offline, "")
	if err := buildIn(context.Background(), p, dir, false, nil); err == nil || !strings.Contains(err.Error(), "offline") || strings.Contains(err.Error(), "private-installer-diagnostic") || !strings.Contains(err.Error(), "libclang==18.1.1, pyyaml==6.0.5") || !strings.Contains(err.Error(), "have not been changed") {
		t.Fatalf("failed install: %v", err)
	}
	if !fileExists(filepath.Join(dataDir, "offline-attempt")) || fileExists(log) {
		t.Fatal("expected only the failed installer to run")
	}

	if err := os.Remove(offline); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(site, "libclang-18.1.1.dist-info"), 0o755); err != nil {
		t.Fatal(err)
	}
	packageTestWrite(t, filepath.Join(toolsDir(), "venv", "lib", "python3.0", "site-packages", "pyyaml-6.0.5.dist-info", "METADATA"), "Name: PyYAML\nVersion: 6.0.5\n")
	for i := 0; i < 2; i++ {
		if err := buildIn(context.Background(), p, dir, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(log)
	want := "pip install --python " + venvBin("python") + " --only-binary :all: --no-deps --reinstall libclang==18.1.1 pyyaml==6.0.5\nbuild\nbuild\n"
	if string(b) != want {
		t.Errorf("calls:\n%s\nwant:\n%s", b, want)
	}
	// An import alone cannot catch a missing library loaded later by the module.
	record := filepath.Join(site, "pyyaml-6.0.5.dist-info", "RECORD")
	packageTestWrite(t, record, string(bytesOf(record))+"yaml/missing.dat,,42\n")
	if err := buildIn(context.Background(), p, dir, false, nil); err != nil {
		t.Fatal(err)
	}
	want += "pip install --python " + venvBin("python") + " --only-binary :all: --no-deps --reinstall pyyaml==6.0.5\nbuild\n"
	if got := string(bytesOf(log)); got != want {
		t.Errorf("repair calls:\n%s\nwant:\n%s", got, want)
	}
}

func TestProjectPackageDeclarationsMustMatchDownload(t *testing.T) {
	packageTestTools(t)
	for _, change := range []string{"added", "modified", "missing"} {
		p := packageTestProject(t, change, "'PyYAML==1'")
		dir := verifyDir(p.ID)
		if change == "added" {
			packageTestWrite(t, manifestPath(p.ID), `{"__commit":"`+testPin+`"}`)
		}
		if change != "missing" {
			packageTestWrite(t, filepath.Join(dir, "pyproject.toml"), "[dependency-groups]\ndev = ['PyYAML==2']\n")
		}
		if err := buildIn(context.Background(), p, dir, false, nil); err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Errorf("%s declaration: %v", change, err)
		}
		if fileExists(filepath.Join(dataDir, "calls")) {
			t.Fatalf("%s declaration reached uv", change)
		}
	}
}

func TestProjectPackageRecovery(t *testing.T) {
	site := packageTestTools(t)
	p := packageTestProject(t, "game", "'PyYAML==1'")
	build := func(ctx context.Context) error { return buildIn(ctx, p, baseDir(p.ID), false, nil) }
	hold := filepath.Join(dataDir, "hold-download")
	packageTestWrite(t, hold, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- build(ctx) }()
	for !fileExists(filepath.Join(site, "pyyaml-1.dist-info")) {
		select {
		case err := <-done:
			t.Fatalf("installer stopped before writing metadata: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("pause during install: %v", err)
	}
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	incomplete := filepath.Join(dataDir, "incomplete")
	packageTestWrite(t, incomplete, "")
	if err := build(context.Background()); err == nil || !strings.Contains(err.Error(), "pyyaml==1") {
		t.Fatalf("accepted incomplete installation after uv exited successfully: %v", err)
	}
	log := filepath.Join(dataDir, "calls")
	if strings.Contains(string(bytesOf(log)), "\nbuild\n") {
		t.Fatal("project ran with an incomplete installation")
	}
	if err := os.Remove(incomplete); err != nil {
		t.Fatal(err)
	}
	if err := build(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(site, "yaml", "__init__.py")); err != nil {
		t.Fatal(err)
	}
	if err := build(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := string(bytesOf(log))
	if strings.Count(calls, "--reinstall pyyaml==1") != 4 || strings.Count(calls, "\nbuild\n") != 2 {
		t.Fatalf("expected a retry after each partial install and missing file: %s", calls)
	}
}

func TestProjectPackageFailureOnDashboardAndConfinedCheck(t *testing.T) {
	packageTestTools(t)
	p := packageTestProject(t, "game", "'PyYAML==1'")
	p.DolPath = "orig/test"
	packageTestWrite(t, filepath.Join(gameDir(p.ID), p.DolPath), "fixture")
	packageTestWrite(t, filepath.Join(dataDir, "offline"), "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		workOn(ctx, p)
	}()
	var reason string
	for {
		stMu.Lock()
		mode := live.Mode
		reason = live.Reason
		stMu.Unlock()
		if mode == "waiting" || ctx.Err() != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if err := resetSrc(p.ID); err != nil {
		t.Fatal(err)
	}
	packageTestWrite(t, filepath.Join(srcDir(p.ID), "src", "try.c"), "int value;\n")
	reply := confinedCheck(context.Background(), p, &Report{}, FnInfo{Name: "try"})
	for where, message := range map[string]string{"dashboard": reason, "AI": reply} {
		if !strings.Contains(message, "pyyaml==1") || !strings.Contains(message, "saved work have not been changed") ||
			!strings.Contains(message, "reconnect") || strings.Contains(message, "private-installer-diagnostic") {
			t.Errorf("%s got %q", where, message)
		}
	}
	if !strings.Contains(reply, "build failed") || fileExists(filepath.Join(dataDir, "calls")) {
		t.Fatalf("unexpected confined build result: %s", reply)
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
	if !packageInstalled(ctx, "pyyaml", "1") || packageInstalled(ctx, "pyyaml", "2") {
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
	if !packageInstalled(ctx, "pyyaml", "2") || packageInstalled(ctx, "pyyaml", "1") {
		t.Fatal("second game did not install its own version")
	}
}
