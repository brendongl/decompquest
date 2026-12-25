package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildNamesTheVersionThePlayerHas(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := Project{ID: "x", Repo: "team/game", OrigDir: "orig/GMSE01"}
	steps := [][]string{{"python", "-B", "configure.py"}, {"ninja", "-j", "2", "build/GMSE01/report.json"}}
	joined := func() string {
		var all []string
		for _, s := range chooseVersion(p, dir, steps) {
			all = append(all, strings.Join(s, " "))
		}
		return strings.Join(all, "; ")
	}
	plain := "python -B configure.py; ninja -j 2 build/GMSE01/report.json"
	write("configure.py", "parser.add_argument('mode')\n")
	write("config/GMSE01/config.yml", "")
	if got := joined(); got != plain {
		t.Errorf("a script without versions got %q", got)
	}
	write("configure.py", "parser.add_argument(\"-v\", \"--version\")\n")
	if got := joined(); got != "python -B configure.py --version GMSE01; ninja -j 2 build/GMSE01/report.json" {
		t.Errorf("got %q", got)
	}
	p.OrigDir = "orig/OTHER"
	if got := joined(); got != plain {
		t.Errorf("an unknown version was passed on: %q", got)
	}
}
