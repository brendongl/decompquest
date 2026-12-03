package main

import (
	"reflect"
	"testing"
)

func TestStretchPanicBuildStepsRequireFullImageGate(t *testing.T) {
	isolateShift(t)
	py, ninja := venvBin("python"), venvBin("ninja")
	configure := []string{py, "-B", "configure.py", "--version", "us"}
	report := []string{ninja, "-j", "3", "build/report.json"}
	if got, want := stretchPanicBuildSteps(py, 3, false), [][]string{configure, report}; !reflect.DeepEqual(got, want) {
		t.Fatalf("partial report steps = %#v, want %#v", got, want)
	}
	if got, want := stretchPanicBuildSteps(py, 3, true), [][]string{configure, {ninja, "-j", "3"}, report}; !reflect.DeepEqual(got, want) {
		t.Fatalf("full verification omitted or reordered linked-image gate: %#v", got)
	}
	for _, jobs := range []int{-3, 0} {
		if got := stretchPanicBuildSteps(py, jobs, true); got[1][2] != "1" || got[2][2] != "1" {
			t.Fatalf("invalid core limit did not default to bounded single job: %#v", got)
		}
	}
}

func TestStretchPanicSourceBoundary(t *testing.T) {
	for _, file := range []string{"src/game/unit.c", "src/game/unit.cp", "src/game/unit.cpp", "src/game/unit.cc", "src/a file.c"} {
		if !stretchPanicSourceAllowed(file) {
			t.Errorf("rejected upstream source %q", file)
		}
	}
	for _, file := range []string{
		"src", "src2/unit.c", "src/header.h", "include/header.h", "config/SLUS_201.82/symbols.txt",
		"config/SLUS_201.82/undefined_funcs_auto.txt", "tools/check.py", "src/unit.s", "src/unit.c.exe",
		"src/../tools/exploit.c", "src/../../unit.c", "/src/unit.c", "C:/src/unit.c", "src\\unit.c",
		"src//unit.c", "src/./unit.c", "../src/unit.c", "src/escape\x00.c", "src/escape\n.c", "src/escape\r.c",
	} {
		if stretchPanicSourceAllowed(file) {
			t.Errorf("allowed non-source or unsafe path %q", file)
		}
	}
}

func TestStretchPanicLintStepsUseTrustedScriptAndSeparateArguments(t *testing.T) {
	got := stretchPanicLintSteps("/isolated tools/python", []string{
		"src/z.cp", "src/a file.c", "src/z.cp", "tools/lint_c.py", "config/game/symbols.txt", "src/../evil.c",
	})
	want := [][]string{
		{"/isolated tools/python", "-B", "tools/lint_c.py", "src/a file.c"},
		{"/isolated tools/python", "-B", "tools/lint_c.py", "src/z.cp"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lint argument lists = %#v, want %#v", got, want)
	}
	if got := stretchPanicLintSteps("python", nil); len(got) != 0 {
		t.Fatalf("unexpected lint command without source changes: %#v", got)
	}
}

func TestStretchPanicGeneratedPathsNeverHideProtectedBuildScripts(t *testing.T) {
	for _, file := range []string{"asm", "asm/game/unit.s", "tools/binutils", "tools/binutils/usr/bin/as", "tools/compilers/mwcc/compiler.exe", "tools/mwccgap/.git/config", "tools/wibo", "tools/objdiff-cli"} {
		if !stretchPanicGeneratedPath(file) {
			t.Errorf("missed generated path %q", file)
		}
	}
	for _, file := range []string{
		"tools", "tools/check.py", "tools/lint_c.py", "tools/download_tool.py", "tools/dps2build.py", "configure.py",
		"config/SLUS_201.82/undefined_funcs_auto.txt", "config/SLUS_201.82/undefined_syms_auto.txt",
		"config/SLUS_201.82/checksum.sha1", "src/game/unit.c", "asm/../tools/check.py", "tools/wibo.py",
		"tools/binutils_evil/check.py", "tools/compilers/../check.py", "/asm/game.s", "tools\\wibo", "",
	} {
		if stretchPanicGeneratedPath(file) {
			t.Errorf("ignored protected or unsafe path %q", file)
		}
	}
}
