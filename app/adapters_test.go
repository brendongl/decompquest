package main

import (
	"context"
	"github.com/sparecycles/sparecycles/internal/recipes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAdapterRejectsUnverifiedGameBeforeBuild(t *testing.T) {
	isolateShift(t)
	for _, repo := range []string{"Teraunce/Gex64Decomp", "Harskov/stretch-panic-usa"} {
		p := applyProjectRecipe(Project{Repo: repo, AIPolicy: "welcomes"})
		dir := t.TempDir()
		input := filepath.Join(dir, filepath.FromSlash(p.DolPath))
		os.MkdirAll(filepath.Dir(input), 0700)
		os.WriteFile(input, []byte("synthetic incorrect game"), 0600)
		for _, full := range []bool{false, true} {
			err := buildIn(context.Background(), p, dir, full, nil)
			if err == nil || !strings.Contains(err.Error(), "saved game copy is missing or changed") {
				t.Fatalf("did not stop before running tools: %v", err)
			}
		}
		if err := verifyAdapterOutput(context.Background(), p, dir); err == nil {
			t.Fatal("unverified output accepted")
		}
	}
}

func TestCopyFilePreservesCompilerPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix executable permissions")
	}
	dir := t.TempDir()
	from, to := filepath.Join(dir, "compiler"), filepath.Join(dir, "copied")
	if err := os.WriteFile(from, []byte("synthetic compiler"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(from, to); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(to)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("executable mode lost: %v %v", info, err)
	}
	if err := os.Symlink(from, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(filepath.Join(dir, "link"), to); err == nil {
		t.Fatal("copied symlink instead of rejecting it")
	}
	contents, _ := os.ReadFile(to)
	if string(contents) != "synthetic compiler" {
		t.Fatal("failed copy damaged prior destination")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".decompquest-copy-") {
			t.Fatal("temporary copy leaked")
		}
	}
}

func TestPS2FullCheckRemovesImageAndStamp(t *testing.T) {
	dir := t.TempDir()
	r, _ := recipes.Lookup("Harskov/stretch-panic-usa")
	os.MkdirAll(filepath.Join(dir, "build"), 0700)
	for _, name := range []string{r.Output, "build/SLUS_201.82.ok", "build/SLUS_201.82.elf"} {
		os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte("stale"), 0600)
	}
	if err := clearAdapterOutput(dir, r); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{r.Output, "build/SLUS_201.82.ok"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Fatalf("stale output retained: %s", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "build", "SLUS_201.82.elf")); err != nil {
		t.Fatal("deleted reusable linked input", err)
	}
	if err := clearAdapterOutput(dir, r); err != nil {
		t.Fatal("not repeatable", err)
	}
}

func TestAdapterPromptMatchesEnforcedPolicy(t *testing.T) {
	for _, repo := range []string{"Teraunce/Gex64Decomp", "Harskov/stretch-panic-usa"} {
		prompt := buildPrompt(Project{Repo: repo}, FnInfo{}, true)
		for _, want := range []string{"Only edit the C/C++ source files under src/", "byte-check the whole game", confineTarget, "reference-only"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s missing %q", repo, want)
			}
		}
		if strings.Contains(prompt, "app marks a file as Matching") {
			t.Fatal("DTK advice leaked into non-DTK adapter")
		}
	}
}

func TestAdapterSourcePolicyCannotDisguiseAssembly(t *testing.T) {
	dir := t.TempDir()
	old, new := filepath.Join(dir, "old.c"), filepath.Join(dir, "new.c")
	os.WriteFile(old, []byte("#include <types.h>\nvoid work(void) {}\n"), 0600)
	for _, source := range []string{
		"#include <types.h>\n__a\\\nsm__(\"nop\");",
		"#include <types.h>\nINCLUDE_\\\nASM(\"original\", work);",
		"#include <types.h>\n#define work other",
		"#include <types.h>\n%:define work other",
	} {
		os.WriteFile(new, []byte(source), 0600)
		if err := adapterSourcePolicy(old, new); err == nil {
			t.Errorf("accepted %q", source)
		}
	}
	os.WriteFile(new, []byte("#include <types.h>\nvoid work(void) { int x = 1; }"), 0600)
	if err := adapterSourcePolicy(old, new); err != nil {
		t.Fatal(err)
	}
}
