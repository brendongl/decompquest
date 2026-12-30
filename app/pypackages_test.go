package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestNeededPackagesAreExactAndKnown(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		want [][2]string
	}{
		"list with comments": {"[project]\nrequires-python = \">=3.12\"\n\n[dependency-groups]\n# pins\ndev = [\n    \"libclang==18.1.1\", # why\n    \"PyYAML==6.0.5\",    # [x]\n]\ndonor = [\"libclang==1.0\"]\n",
			[][2]string{{"libclang", "18.1.1"}, {"pyyaml", "6.0.5"}}},
		"one line, Windows line ends": {"[dependency-groups]\r\ndev = ['PyYAML==6.0.5']\r\n", [][2]string{{"pyyaml", "6.0.5"}}},
		"unknown, inexact, elsewhere": {"[dependency-groups]\ndev = [\n \"splat64[mips]==1.0\",\n \"libclang>=18\",\n \"evil==1\",\n # \"libclang==1\",\n \"libclang @ https://example.com/a.whl\",\n]\n", nil},
		"another section":             {"[tool.x]\ndev = [\"libclang==18.1.1\"]\n[dependency-groups]\nother = []\n[tool.y]\ndev = [\"libclang==18.1.1\"]\n", nil},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := neededPackages(dir); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if got := neededPackages(t.TempDir()); got != nil {
		t.Errorf("no pyproject.toml: %v", got)
	}
}

func TestProjectPackagesAreInstalledOnceBeforeTheBuild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script in place of uv")
	}
	setupHandIn(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	log, dir := filepath.Join(t.TempDir(), "calls"), baseDir("game")
	site := filepath.Join(toolsDir(), "venv", "lib", "python3.12", "site-packages")
	for _, d := range []string{dir, site, filepath.Join(toolsDir(), "bin"), filepath.Dir(venvBin("python"))} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "pyproject.toml"), "[dependency-groups]\ndev = [\"libclang==18.1.1\", \"PyYAML==6.0.5\"]\n")
	write(manifestPath("game"), `{"__commit":"`+testPin+`"}`)
	write(venvBin("python"), "#!/bin/sh\necho build >> '"+log+"'\n")
	write(venvBin("ninja"), "#!/bin/sh\nexit 0\n")
	uv := filepath.Join(toolsDir(), "bin", "uv")
	p := Project{ID: "game", Game: "Quest", Repo: "them/game", Branch: "main", Pin: testPin, Report: "report.json"}

	write(uv, "#!/bin/sh\necho offline; exit 2\n")
	if err := buildIn(context.Background(), p, dir, false, nil); err == nil || !strings.Contains(err.Error(), "offline") || !strings.Contains(err.Error(), "libclang==18.1.1, pyyaml==6.0.5") || !strings.Contains(err.Error(), "have not been changed") {
		t.Fatalf("failed install: %v", err)
	}
	if fileExists(log) {
		t.Fatal("the project's script ran without its packages")
	}

	write(uv, "#!/bin/sh\necho \"$@\" >> '"+log+"'\nmkdir -p '"+site+"/pyyaml-6.0.5.dist-info'\n")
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
