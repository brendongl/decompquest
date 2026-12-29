package main

import (
	"regexp"
	"strings"
	"testing"
)

// patternCase is one accepted or rejected example for a catalogue validation pattern.
type patternCase struct {
	name  string
	input string
	want  bool
}

func checkPattern(t *testing.T, re *regexp.Regexp, tests []patternCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := re.MatchString(tt.input); got != tt.want {
				t.Fatalf("%s.MatchString(%q)=%v, want %v", re, tt.input, got, tt.want)
			}
		})
	}
}

func TestSafeIDPattern(t *testing.T) {
	checkPattern(t, safeID, []patternCase{
		{"simple", "fsa", true},
		{"single character", "a", true},
		{"digits first", "007", true},
		{"hyphen and underscore", "mario-party_4", true},
		{"maximum length 41", "a" + strings.Repeat("b", 40), true},
		{"empty", "", false},
		{"too long 42", "a" + strings.Repeat("b", 41), false},
		{"uppercase", "Fsa", false},
		{"leading hyphen", "-fsa", false},
		{"leading underscore", "_fsa", false},
		{"dot", "fsa.json", false},
		{"space", "fsa game", false},
		{"traversal", "../etc", false},
		{"embedded traversal", "fsa/../x", false},
		{"forward slash", "fsa/x", false},
		{"backslash", "fsa\\x", false},
		{"trailing newline", "fsa\n", false},
	})
}

func TestSafeRepoPattern(t *testing.T) {
	checkPattern(t, safeRepo, []patternCase{
		{"owner and name", "doldecomp/melee", true},
		{"mixed case owner", "Zeldaret/tp", true},
		{"dot underscore hyphen", "Owner-Name/repo.name_1", true},
		{"git suffix", "doldecomp/melee.git", true},
		{"empty", "", false},
		{"missing owner", "/melee", false},
		{"missing name", "doldecomp/", false},
		{"no slash", "melee", false},
		{"three segments", "doldecomp/melee/tree", false},
		{"traversal segment", "doldecomp/../melee", false},
		{"https url", "https://github.com/doldecomp/melee", false},
		{"host prefix", "github.com/doldecomp/melee", false},
		{"ssh url", "git@github.com:doldecomp/melee.git", false},
		{"query string", "doldecomp/melee?ref=main", false},
		{"space", "doldecomp/melee x", false},
		{"backslash", "doldecomp\\melee", false},
		{"trailing newline", "doldecomp/melee\n", false},
	})
}

func TestSafeColorPattern(t *testing.T) {
	checkPattern(t, safeColor, []patternCase{
		{"three digit", "#fff", true},
		{"three digit uppercase", "#FFF", true},
		{"four digit", "#abcd", true},
		{"six digit", "#2980b9", true},
		{"six digit uppercase", "#2980B9", true},
		{"eight digit", "#2980b9ff", true},
		{"empty", "", false},
		{"hash only", "#", false},
		{"two digits", "#ff", false},
		{"nine digits", "#123456789", false},
		{"missing hash", "2980b9", false},
		{"named colour", "red", false},
		{"rgb function", "rgb(41,128,185)", false},
		{"non hex letters", "#ggg", false},
		{"css property prefix", "color:#fff", false},
		{"css declaration injection", "#2980b9;color:red", false},
		{"css block injection", "#fff}body{display:none", false},
		{"url function", "url(javascript:alert(1))", false},
		{"trailing space", "#2980b9 ", false},
		{"trailing newline", "#2980b9\n", false},
	})
}

const testPin = "fedcba9876543210fedcba9876543210fedcba98"

func TestProjectAvailableOnlyForUnfinishedSupportedWork(t *testing.T) {
	tests := []struct {
		name string
		p    Project
		want bool
	}{
		{"active", Project{Pin: testPin, Supported: true, ProgressPct: 64}, true},
		{"unsupported", Project{Supported: false, ProgressPct: 64}, false},
		{"nobody checked its build scripts", Project{Supported: true, ProgressPct: 64}, false},
		{"finished flag", Project{Pin: testPin, Supported: true, Finished: true, ProgressPct: 99}, false},
		{"finished percentage", Project{Pin: testPin, Supported: true, ProgressPct: 99.995}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := projectAvailable(tt.p); got != tt.want {
				t.Fatalf("projectAvailable()=%v, want %v", got, tt.want)
			}
		})
	}
}
