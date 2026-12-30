package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProjectPackagesAreExactAndNeverClash(t *testing.T) {
	exact, version := regexp.MustCompile(`^[A-Za-z0-9_.-]+==[0-9][0-9A-Za-z.]*$`), map[string]string{}
	separators := regexp.MustCompile(`[-_.]+`)
	distribution := func(pin string) string {
		name, _, _ := strings.Cut(pin, "==")
		return separators.ReplaceAllString(strings.ToLower(name), "-")
	}
	for _, pin := range []string{"foo-bar==1", "Foo_bar==2", "foo.._-bar==3"} {
		if distribution(pin) != "foo-bar" {
			t.Errorf("%q must be checked against all other pins for foo-bar", pin)
		}
	}
	for repo, packages := range projectPackages {
		if repo != strings.ToLower(repo) {
			t.Errorf("%s is never found: names are compared in lower case", repo)
		}
		for _, pin := range packages {
			name := distribution(pin)
			if !exact.MatchString(pin) || version[name] != "" && version[name] != pin {
				t.Errorf("%s: %q is not one exact version for every game (%s)", repo, pin, version[name])
			}
			version[name] = pin
		}
	}
}

// Run the test executable as the three build tools, including on Windows.
func TestMain(m *testing.M) {
	if dir := os.Getenv("DQ_TEST_PACKAGE_DIR"); dir != "" {
		dataDir = dir
		if err := runPackageTool(os.Args[0], os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	os.Exit(m.Run())
}

func putPackageTool(path string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return copyFile(self, path)
}

func runPackageTool(tool string, args []string) error {
	py := venvBin("python")
	const pins = "libclang==18.1.1 PyYAML==6.0.5"
	switch tool {
	case py:
		if !slices.Equal(args, []string{"-B", "configure.py"}) || string(bytesOf(py+".packages")) != pins {
			return fmt.Errorf("configure.py needs %s", pins)
		}
		return os.WriteFile("build.ninja", []byte(pins), 0600)
	case venvBin("ninja"):
		if string(bytesOf("build.ninja")) != pins {
			return fmt.Errorf("build started before configure.py saw the packages")
		}
		match, err := os.ReadFile("src/a.c")
		if err != nil {
			return err
		}
		report := fmt.Sprintf(`{"measures":{"total_code":"16"},"units":[{"name":"u","metadata":{"source_path":"src/a.c"},"functions":[{"name":"fn","size":"16","fuzzy_match_percent":%s}]}]}`, match)
		return os.WriteFile("report.json", []byte(report), 0600)
	case filepath.Join(toolsDir(), "bin", exe("uv")):
		local, err := os.Stat(filepath.Join("bin", exe("uv")))
		if installed, statErr := os.Stat(tool); err != nil || statErr != nil || !os.SameFile(local, installed) {
			return fmt.Errorf("wrong installer directory")
		}
		for _, key := range []string{"UV_TARGET", "UV_INDEX_URL", "UV_CONFIG_FILE", "Uv_Prefix"} {
			if _, ok := os.LookupEnv(key); ok {
				return fmt.Errorf("inherited %s", key)
			}
		}
		if os.Getenv("UV_CACHE_DIR") != filepath.Join(toolsDir(), "uv-cache") || os.Getenv("UV_PYTHON_INSTALL_DIR") != filepath.Join(toolsDir(), "python") {
			return fmt.Errorf("wrong uv directories")
		}
		calls, err := os.OpenFile(filepath.Join(toolsDir(), "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer calls.Close()
		fmt.Fprintln(calls, strings.Join(args, " "))
		if os.Getenv("DQ_TEST_OFFLINE") == "1" {
			return fmt.Errorf("offline")
		}
		if slices.Equal(args, []string{"--no-config", "venv", "--python", "3.12", "--managed-python", filepath.Join(toolsDir(), "venv")}) {
			return putPackageTool(py)
		}
		if slices.Equal(args, []string{"--no-config", "pip", "install", "--python", py, "ninja", "certifi"}) {
			pem := filepath.Join(toolsDir(), "venv", "Lib", "site-packages", "certifi", "cacert.pem")
			if err := os.MkdirAll(filepath.Dir(pem), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(pem, nil, 0600); err != nil {
				return err
			}
			return putPackageTool(venvBin("ninja"))
		}
		if slices.Equal(args, []string{"--no-config", "pip", "install", "--python", py, "--only-binary", ":all:", "--no-deps", "libclang==18.1.1", "PyYAML==6.0.5"}) {
			return os.WriteFile(py+".packages", []byte(pins), 0600)
		}
	}
	return fmt.Errorf("unexpected command %s %q", tool, args)
}

func packageFixture(t *testing.T) Project {
	t.Helper()
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	t.Setenv("DQ_TEST_PACKAGE_DIR", dataDir)
	t.Setenv("UV_TARGET", t.TempDir())
	t.Setenv("UV_INDEX_URL", "https://example.invalid/simple")
	t.Setenv("UV_CONFIG_FILE", filepath.Join(t.TempDir(), "uv.toml"))
	t.Setenv("UV_CACHE_DIR", t.TempDir())
	t.Setenv("Uv_Prefix", t.TempDir())
	t.Setenv("UV_PYTHON_INSTALL_DIR", t.TempDir())
	old := downloadUV
	t.Cleanup(func() { downloadUV = old })
	downloadUV = func() error { return putPackageTool(filepath.Join(toolsDir(), "bin", exe("uv"))) }
	return Project{ID: "fsa", Game: "Quest", Repo: "Sh1ftmaker/FSA", Pin: testPin, DolPath: "main.dol", Report: "report.json"}
}

func TestProjectPackagesAreInstalledOnce(t *testing.T) {
	ctx, p := context.Background(), packageFixture(t)
	calls := filepath.Join(toolsDir(), "calls")
	uv := filepath.Join(toolsDir(), "bin", exe("uv"))
	if err := os.MkdirAll(filepath.Dir(venvBin("python")), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := ensureAdapterTools(ctx, Project{ID: "other", Repo: "them/other"}); err != nil || fileExists(calls) || fileExists(uv) {
		t.Fatalf("a game that needs no packages: %v", err)
	}
	t.Setenv("DQ_TEST_OFFLINE", "1")
	if err := ensureAdapterTools(ctx, p); err == nil || !strings.Contains(err.Error(), "offline") || !strings.Contains(err.Error(), "libclang==18.1.1") || !strings.Contains(err.Error(), "have not been changed") {
		t.Fatalf("failed install: %v", err)
	}
	t.Setenv("DQ_TEST_OFFLINE", "0")
	if err := ensureAdapterTools(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(uv); err != nil {
		t.Fatal(err)
	}
	if err := ensureAdapterTools(ctx, p); err != nil || fileExists(uv) {
		t.Fatalf("an up-to-date Python should not need uv: %v", err)
	}
	line := "--no-config pip install --python " + venvBin("python") + " --only-binary :all: --no-deps libclang==18.1.1 PyYAML==6.0.5\n"
	if b, _ := os.ReadFile(calls); string(b) != line+line { // the failed one, then once more
		t.Errorf("calls:\n%s", b)
	}
	if err := os.RemoveAll(filepath.Join(toolsDir(), "venv")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(venvBin("python")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureAdapterTools(ctx, p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(calls); strings.Count(string(b), line) != 3 {
		t.Errorf("a new Python did not get the packages:\n%s", b)
	}
}

func TestWorkOnceInstallsProjectPackagesBeforeFirstBuild(t *testing.T) {
	p := packageFixture(t)
	if err := os.MkdirAll(gameDir(p.ID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir(p.ID), p.DolPath), nil, 0600); err != nil {
		t.Fatal(err)
	}
	(&standIn{upstream: map[string]string{"configure.py": "# needs the packages", "src/a.c": "0\n"}}).write(p.ID)
	// Keep target selection offline. The shift is off, so it stops before AI work.
	st.ProjectPct, st.ProjectCode = map[string]float64{}, map[string]float64{}
	oldOpen, oldMoved := openSeen, movedSeen
	t.Cleanup(func() { openSeen, movedSeen = oldOpen, oldMoved })
	openSeen = map[string]openWork{strings.ToLower(p.Repo): {At: time.Now()}}
	movedSeen = map[string]movedFiles{p.ID: {at: time.Now(), commit: p.Pin}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := workOnce(ctx, p); err != nil || ctx.Err() != nil || st.ProjectCode[p.ID] != 16 {
		t.Fatalf("first build did not produce a report: %v (context %v)", err, ctx.Err())
	}
	want := "--no-config venv --python 3.12 --managed-python " + filepath.Join(toolsDir(), "venv") + "\n" +
		"--no-config pip install --python " + venvBin("python") + " ninja certifi\n" +
		"--no-config pip install --python " + venvBin("python") + " --only-binary :all: --no-deps libclang==18.1.1 PyYAML==6.0.5\n"
	if got := string(bytesOf(filepath.Join(toolsDir(), "calls"))); got != want {
		t.Fatalf("unexpected setup sequence:\n%s", got)
	}
}

func TestWaitingWorkPreparesProjectPackages(t *testing.T) {
	p := packageFixture(t)
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(gameDir(p.ID), p.DolPath), "")
	code := &standIn{upstream: map[string]string{"src/a.c": "0\n"}}
	code.write(p.ID)
	write(filepath.Join(acceptedDir(p.ID), "src/a.c"), "100\n")
	pc := &Piece{ID: "saved", Project: p.ID, Unit: "u", Function: "fn", Source: "src/a.c", Status: "ready"}
	st.Pieces = []*Piece{pc}
	if err := recordVerified(p.ID); err != nil {
		t.Fatal(err)
	}
	markRecheck(p.ID)
	oldCode := newestCode
	t.Cleanup(func() { newestCode = oldCode; delete(recheckAt, p.ID) })
	newestCode = func(_ context.Context, p Project) error {
		code.upstream["configure.py"] = "# requires the new packages\n"
		code.write(p.ID)
		return nil
	}

	// The Python environment survived, but its installer was removed.
	for _, tool := range []string{"python", "ninja"} {
		if err := putPackageTool(venvBin(tool)); err != nil {
			t.Fatal(err)
		}
	}
	pem := filepath.Join(toolsDir(), "venv", "Lib", "site-packages", "certifi", "cacert.pem")
	write(pem, "existing")
	t.Setenv("DQ_TEST_OFFLINE", "1")
	ctx := context.Background()
	recheckAt[p.ID] = time.Now() // even a retry using the last download needs the new Python prepared
	if err := checkWaitingWork(ctx, p); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("expected installation failure before building, got %v", err)
	}
	if !loadLedger(p.ID).Recheck || pc.Status != "ready" || string(bytesOf(filepath.Join(acceptedDir(p.ID), pc.Source))) != "100\n" {
		t.Fatal("failed install disturbed the waiting piece")
	}
	delete(recheckAt, p.ID) // the next attempt also fetches newer scripts
	t.Setenv("DQ_TEST_OFFLINE", "0")
	if err := checkWaitingWork(ctx, p); err != nil {
		t.Fatal(err)
	}
	if string(bytesOf(pem)) != "existing" {
		t.Fatal("restoring uv rebuilt a healthy Python environment")
	}
	if l := loadLedger(p.ID); l.Recheck || len(l.Steps) != 1 || pc.Status != "ready" || !fileExists(filepath.Join(verifyDir(p.ID), "configure.py")) {
		t.Fatalf("saved work did not pass rechecking: %+v", l)
	}
}
