package main

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

func TestGex64BuildStepsKeepIndependentReportAndFullBuildSeparate(t *testing.T) {
	partial := gex64BuildSteps("/isolated/python", 3, false)
	full := gex64BuildSteps("/isolated/python", 3, true)
	if len(partial) != 4 || len(full) != 7 || !reflect.DeepEqual(full[3:], partial) {
		t.Fatalf("unexpected steps: partial=%v full=%v", partial, full)
	}
	if !reflect.DeepEqual(partial[0], []string{"/isolated/python", "-B", "-m", "splat", "split", "gexenterthegecko.yaml", "--make-full-disasm-for-code"}) {
		t.Fatalf("independent target generation missing: %v", partial[0])
	}
	if !reflect.DeepEqual(full[:3], [][]string{{"make", "clean"}, {"/isolated/python", "-B", "-m", "splat", "split", "gexenterthegecko.yaml"}, {"make", "-j", "3", "build"}}) {
		t.Fatalf("whole-ROM build must precede original-assembly report generation: %v", full[:3])
	}
	if got := gex64BuildSteps("python", 0, false)[1]; !reflect.DeepEqual(got, []string{"make", "-j", "1", "buildobjdiff"}) {
		t.Fatalf("non-positive job count must not mean unlimited: %v", got)
	}
}

func n64Fixture(t *testing.T, source string) (string, *Report) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "unit.c"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "objdiff.json"), []byte(`{"units":[{"name":"unit","base_path":"build/src/unit.o"},{"name":"assembly","base_path":null}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	r := &Report{Fns: map[string]FnInfo{
		"unit|stub":          {Unit: "unit", Name: "stub", Size: 16, Match: 100},
		"unit|real":          {Unit: "unit", Name: "real", Size: 16, Match: 100},
		"assembly|unwritten": {Unit: "assembly", Name: "unwritten", Size: 32, Match: 100},
	}, UnitFns: map[string][]string{"unit": {"unit|stub", "unit|real"}, "assembly": {"assembly|unwritten"}}}
	return dir, r
}

func TestGex64ReportDoesNotCreditOriginalAssembly(t *testing.T) {
	dir, r := n64Fixture(t, "INCLUDE_ASM (\n \"asm/nonmatchings/unit\",\n stub\n);\nvoid real(void) {}\n")
	if err := normalizeGex64Report(dir, r); err != nil {
		t.Fatal(err)
	}
	if r.Fns["unit|stub"].Match != 0 || r.Fns["assembly|unwritten"].Match != 0 || r.Fns["unit|real"].Match != 100 {
		t.Fatalf("original assembly credited or real C lost: %+v", r.Fns)
	}
	if r.TotalCode != 64 || r.MatchedCode != 16 || r.MatchedCodePct != 25 {
		t.Fatalf("incorrect C progress: %+v", r)
	}
	if r.Fns["unit|stub"].Source != "src/unit.c" || r.Fns["assembly|unwritten"].Source != "" {
		t.Fatal("source mapping incorrect")
	}
}

func TestGex64ReportCreditsReplacementOnlyFromActualScore(t *testing.T) {
	dir, r := n64Fixture(t, "void stub(void) {}\nvoid real(void) {}\n")
	r.Fns["unit|stub"] = FnInfo{Unit: "unit", Name: "stub", Size: 16, Match: 92}
	if err := normalizeGex64Report(dir, r); err != nil {
		t.Fatal(err)
	}
	if r.Fns["unit|stub"].Match != 92 || r.MatchedCode != 16 {
		t.Fatal("replacement C was promoted without a byte match")
	}
}

func TestGex64ReportRejectsUnsafeOrAmbiguousMapping(t *testing.T) {
	for _, mapping := range []string{
		`{"units":[{"name":"unit","base_path":"build/src/../../secret.o"}]}`,
		`{"units":[{"name":"unit","base_path":"/src/unit.o"}]}`,
		`{"units":[{"name":"unit","base_path":"build/src/unit.o"},{"name":"unit","base_path":"build/src/other.o"}]}`,
		`{"units":[{"name":"unit","base_path":"build/src/missing.o"}]}`,
		`{"units":[]}`,
	} {
		t.Run(mapping, func(t *testing.T) {
			dir, r := n64Fixture(t, "void real(void) {}")
			if err := os.WriteFile(filepath.Join(dir, "objdiff.json"), []byte(mapping), 0600); err != nil {
				t.Fatal(err)
			}
			if err := normalizeGex64Report(dir, r); err == nil {
				t.Fatal("unsafe or missing mapping accepted")
			}
		})
	}
}

func TestAdapterReportRejectsUnknownMacroAndInvalidScores(t *testing.T) {
	t.Run("unknown macro", func(t *testing.T) {
		dir, r := n64Fixture(t, "INCLUDE_ASM(PATH, stub);")
		if err := normalizeGex64Report(dir, r); err == nil {
			t.Fatal("unrecognized placeholder syntax silently accepted")
		}
	})
	for _, score := range []float64{-1, 101, math.NaN(), math.Inf(1)} {
		dir, r := n64Fixture(t, "void real(void) {}")
		f := r.Fns["unit|real"]
		f.Match = score
		r.Fns["unit|real"] = f
		if err := normalizeGex64Report(dir, r); err == nil {
			t.Fatalf("invalid score %v accepted", score)
		}
	}
}

func TestAdapterReportRejectsEscapingSourceSymlink(t *testing.T) {
	dir, r := n64Fixture(t, "void real(void) {}")
	outside := filepath.Join(t.TempDir(), "other.c")
	if err := os.WriteFile(outside, []byte("void real(void) {}"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "src", "linked.c")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	err := normalizeAdapterReport(dir, r, map[string]string{"unit": "src/linked.c", "assembly": ""})
	if err == nil || !strings.Contains(err.Error(), "leaves") {
		t.Fatalf("escaping symlink accepted: %v", err)
	}
}

func TestAdapterReportMultipleMacroPlaceholders(t *testing.T) {
	dir, r := n64Fixture(t, "INCLUDE_ASM(\"asm/nonmatchings/unit\", stub);\nINCLUDE_RODATA(\"asm/nonmatchings/unit\", real);")
	if err := normalizeGex64Report(dir, r); err != nil {
		t.Fatal(err)
	}
	if r.MatchedCode != 0 || r.MatchedCodePct != 0 {
		t.Fatal("placeholder data counted as C")
	}
}

func TestGex64HandwrittenAssemblyIsNeverCProgress(t *testing.T) {
	dir, r := n64Fixture(t, "void real(void) {}")
	if err := os.WriteFile(filepath.Join(dir, "src", "original.s"), []byte("# Synthetic original assembly fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	config := `{"units":[{"name":"unit","base_path":"build/src/unit.o"},{"name":"assembly","base_path":"build/src/../src/original.o"}]}`
	if err := os.WriteFile(filepath.Join(dir, "objdiff.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := normalizeGex64Report(dir, r); err != nil {
		t.Fatal(err)
	}
	if r.Fns["assembly|unwritten"].Source != "" || r.Fns["assembly|unwritten"].Match != 0 {
		t.Fatal("handwritten assembly credited as C")
	}
}

func TestAdapterReportCanUseConsistentTrustedReportMetadata(t *testing.T) {
	dir, r := n64Fixture(t, "INCLUDE_ASM(\"asm/unit\", stub); void real(void) {}")
	for key, f := range r.Fns {
		if f.Unit == "unit" {
			f.Source = "src/unit.c"
			r.Fns[key] = f
		}
	}
	if err := normalizeAdapterReport(dir, r, nil); err != nil {
		t.Fatal(err)
	}
	if r.Fns["unit|stub"].Match != 0 || r.Fns["unit|real"].Match != 100 {
		t.Fatal("report metadata path failed to mask assembly")
	}
	f := r.Fns["unit|real"]
	f.Source = "src/other.c"
	r.Fns["unit|real"] = f
	if err := normalizeAdapterReport(dir, r, nil); err == nil || !strings.Contains(err.Error(), "inconsistent") {
		t.Fatalf("inconsistent per-unit metadata accepted: %v", err)
	}
}

func TestAdapterReportCannotHidePlaceholderWithCFormatting(t *testing.T) {
	for _, source := range []string{
		"INCLUDE_ASM /* comment */ (\"asm/unit\", /* name */ stub); void real(void) {}",
		"INC\\\nLUDE_ASM(\"asm/unit\", stub); void real(void) {}",
		"INC\\\r\nLUDE_ASM(\"asm/unit\", stub); void real(void) {}",
	} {
		dir, r := n64Fixture(t, source)
		if err := normalizeGex64Report(dir, r); err != nil {
			t.Fatal(err)
		}
		if r.Fns["unit|stub"].Match != 0 {
			t.Fatalf("formatted assembly placeholder credited: %q", source)
		}
	}
}

func TestAdapterSourceTextDoesNotTreatCommentsInsideStringsAsComments(t *testing.T) {
	source := `INCLUDE_ASM("asm//unit", stub); /* INCLUDE_ASM */ void real(void) {}`
	dir, r := n64Fixture(t, source)
	if err := normalizeGex64Report(dir, r); err != nil {
		t.Fatal(err)
	}
	if r.Fns["unit|stub"].Match != 0 || r.Fns["unit|real"].Match != 100 {
		t.Fatal("comment/string handling changed assembly classification")
	}
}

func TestGex64SelectiveSourceAllowlist(t *testing.T) {
	r := recipes.Recipe{ID: "n64-gex"}
	for _, rel := range []string{"README.md", ".gitignore", "makefile", "gexenterthegecko.yaml", "genobjdiff.py", "diffcheck.py", "symbol_addrs.txt", "requirements.txt", "hasm.source.txt", "mips1.source.txt", "mips3.source.txt", "libkmc.source.txt", "src/1.c", "src/libkmc/mmuldi3.s", "include/PR/ultratypes.h", "include/labels.inc", "tools/gcc", "tools/as", "tools/cc1", "tools/objdiff"} {
		if !recipeSourceAllowed(r, rel) {
			t.Errorf("required source rejected: %s", rel)
		}
	}
	for _, rel := range []string{"", ".", "../src/a.c", "src/../secret.c", "/src/a.c", "src//a.c", "src/./a.c", "src\\a.c", "src/a.c\x00", "src/C:a.c", "src/Findings/a.c", "src/findings/nested/a.s", "src/FINDINGS/a.c", "src/Findings/model.obj", "gex64.z64", "rom.z64", "src/data.bin", "include/data.bin", "tools/mips64-elf-as.exe", "tools/ef.sh", ".github/workflows/build.yml", "unknown.py", "src/symlink"} {
		if recipeSourceAllowed(r, rel) {
			t.Errorf("unreviewed or unsafe file accepted: %q", rel)
		}
	}
}
