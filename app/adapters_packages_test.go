package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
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

func TestProjectPackagesAreInstalledOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script in place of uv")
	}
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	t.Setenv("UV_TARGET", t.TempDir())
	t.Setenv("UV_INDEX_URL", "https://example.invalid/simple")
	t.Setenv("UV_CONFIG_FILE", filepath.Join(t.TempDir(), "uv.toml"))
	t.Setenv("UV_CACHE_DIR", t.TempDir())
	t.Setenv("Uv_Prefix", t.TempDir())
	calls, uv := filepath.Join(t.TempDir(), "calls"), filepath.Join(toolsDir(), "bin", "uv")
	for _, d := range []string{filepath.Dir(uv), filepath.Dir(venvBin("python"))} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fakeUV := func(rest string) {
		t.Helper()
		if err := os.WriteFile(uv, []byte("#!/bin/sh\necho \"$@\" >> '"+calls+"'\n"+rest+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, p := context.Background(), Project{ID: "fsa", Game: "Quest", Repo: "Sh1ftmaker/FSA"}

	fakeUV("exit 0")
	if err := ensureAdapterTools(ctx, Project{ID: "other", Repo: "them/other"}); err != nil || fileExists(calls) {
		t.Fatalf("a game that needs no packages: %v", err)
	}
	fakeUV("echo offline; exit 2")
	if err := ensureAdapterTools(ctx, p); err == nil || !strings.Contains(err.Error(), "offline") || !strings.Contains(err.Error(), "libclang==18.1.1") || !strings.Contains(err.Error(), "have not been changed") {
		t.Fatalf("failed install: %v", err)
	}
	fakeUV(`[ -z "${UV_TARGET+x}${UV_INDEX_URL+x}${UV_CONFIG_FILE+x}${Uv_Prefix+x}" ] || exit 3
[ "$UV_CACHE_DIR" = "${0%/bin/uv}/uv-cache" ] && [ ./bin/uv -ef "$0" ] || exit 4`)
	for i := 0; i < 2; i++ {
		if err := ensureAdapterTools(ctx, p); err != nil {
			t.Fatal(err)
		}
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

func TestWaitingWorkPreparesProjectPackages(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts in place of uv, Python and ninja")
	}
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	p := Project{ID: "fsa", Repo: "Sh1ftmaker/FSA", Pin: testPin, DolPath: "main.dol", Report: "report.json"}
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

	uv := filepath.Join(toolsDir(), "bin", "uv")
	write(venvBin("python"), "#!/bin/sh\ntest -f \"$0.packages\"\n")
	write(venvBin("ninja"), `#!/bin/sh
read match < src/a.c
echo '{"units":[{"name":"u","functions":[{"name":"fn","fuzzy_match_percent":'$match'}]}]}' > report.json
`)
	write(uv, "#!/bin/sh\necho offline; exit 2\n")
	ctx := context.Background()
	recheckAt[p.ID] = time.Now() // even a retry using the last download needs the new Python prepared
	if err := checkWaitingWork(ctx, p); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("expected installation failure before building, got %v", err)
	}
	if !loadLedger(p.ID).Recheck || pc.Status != "ready" || string(bytesOf(filepath.Join(acceptedDir(p.ID), pc.Source))) != "100\n" {
		t.Fatal("failed install disturbed the waiting piece")
	}
	delete(recheckAt, p.ID) // the next attempt also fetches newer scripts
	write(uv, "#!/bin/sh\n: > \"$5.packages\"\n")
	if err := checkWaitingWork(ctx, p); err != nil {
		t.Fatal(err)
	}
	if l := loadLedger(p.ID); l.Recheck || len(l.Steps) != 1 || pc.Status != "ready" || !fileExists(filepath.Join(verifyDir(p.ID), "configure.py")) {
		t.Fatalf("saved work did not pass rechecking: %+v", l)
	}
}
