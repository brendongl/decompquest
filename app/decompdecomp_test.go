package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"
)

func TestDecompdecompOverlayNames(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	cmd := exec.Command("python3", "-m", "unittest", "decompdecomp.test_dq_dd")
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("overlay name tests: %v\n%s", err, out)
	}
}

func TestDecompdecompCatalogueEntryNeedsReviewedRepository(t *testing.T) {
	p, ok := ddApply(Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "welcomes", Template: "anything", SHA1: "other"})
	if !ok || p.Template != ddTemplate || p.SHA1 != ddRepos["ensapra/champions-of-norrath"] {
		t.Fatalf("reviewed save was not applied: %+v", p)
	}
	if _, ok := ddApply(Project{Repo: "somebody/else", Template: ddTemplate}); ok {
		t.Fatal("an unreviewed repository must not get this adapter")
	}
	if projectAvailable(Project{Repo: "somebody/else", Template: ddTemplate, Supported: true}) {
		t.Fatal("a catalogue entry must not enable the adapter by itself")
	}
	if p, _ := ddApply(Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "unknown"}); p.Supported {
		t.Fatal("unconfirmed AI policy must stay unsupported")
	}
}

// The helper's replies are decoded into structs: a flag must not share a name with a count.
func TestDecompdecompReplyKeysDoNotClash(t *testing.T) {
	var rec struct {
		Done bool `json:"done"`
		ddTotals
	}
	if err := json.Unmarshal([]byte(`{"done":true,"total":3,"matched":2,"open":1,"total_bytes":8,"matched_bytes":4}`), &rec); err != nil {
		t.Fatal(err)
	}
	if !rec.Done || rec.Matched != 2 {
		t.Fatalf("%+v", rec)
	}
}

func TestDecompdecompForwardsOnlyMatchingSessionLesson(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	const (
		match = `{"matched":true,"percent":100}`
		near  = `{"matched":false,"percent":95}`
		miss  = `{"matched":false,"percent":50}`
	)
	lessonName := regexp.MustCompile(`\blesson(-[a-z0-9]+)?\.txt\b`)
	for _, tc := range []struct {
		name     string
		verdicts []string
		retry    string
		want     string
	}{
		{"match", []string{match}, "", "first lesson"},
		{"near at reserve", []string{near}, "", ""},
		{"provider switched at reserve", []string{near}, "", ""},
		{"miss", []string{miss}, "", ""},
		{"matching retry", []string{near, match}, "second lesson", "second lesson"},
		{"matching retry without lesson", []string{near, match}, "", ""},
		{"unsuccessful retry", []string{near, miss}, "second lesson", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateShift(t)
			cfg.Provider, cfg.ShiftActive = "codex", true
			st.UsageProvider, st.UsageAt, st.WeeklyPct = "codex", time.Now(), 0
			st.Tried = make(map[string]int)
			p := Project{ID: "game"}
			for _, dir := range []string{scDir(p.ID), ddWorkDir(p.ID, 0)} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			sessions, checks := 0, 0
			codex := func(_ context.Context, work, prompt, _, effort, _ string, _ func(string)) RunResult {
				sessions++
				if sessions > 1 && tc.name == "provider switched at reserve" {
					t.Fatal("Codex retried using Claude's allowance")
				}
				file := lessonName.FindString(prompt)
				if file == "" {
					t.Fatal("prompt omitted the lesson filename")
				}
				lesson := "first lesson"
				if sessions == 2 {
					lesson = tc.retry
				}
				if lesson != "" {
					if err := os.WriteFile(filepath.Join(work, file), []byte(lesson), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(work, "attempt.c"), []byte(effort), 0600); err != nil {
					t.Fatal(err)
				}
				if tc.name == "near at reserve" || tc.name == "provider switched at reserve" {
					return RunResult{WeeklyPct: 75}
				}
				return RunResult{}
			}
			// Stop at the helper boundary, before saving a synthetic match.
			accepted := errors.New("accept called")
			helper := func(ctx context.Context, _ Project, out any, input []byte, args ...string) error {
				if tc.name == "near at reserve" {
					// Exercise the same check as the runner's 15-second watcher.
					if stopReason() != "" || ctx.Err() != nil || canWork() == "" || st.WeeklyPct != 75 {
						t.Fatal("reserve must block the retry while allowing verification and saving")
					}
				}
				switch args[0] {
				case "verify":
					if tc.name == "provider switched at reserve" {
						if canWork() == "" || st.WeeklyPct != 75 {
							t.Fatal("Codex did not reach the reserve")
						}
						withConfig(func(c *Config) { c.Provider = "claude" })
						if canWork() != "" {
							t.Fatal("Claude should have room for work")
						}
					}
					if checks >= len(tc.verdicts) || len(input) != 0 {
						t.Fatalf("unexpected verification %d with input %q", checks+1, input)
					}
					checks++
					return json.Unmarshal([]byte(tc.verdicts[checks-1]), out)
				case "accept":
					if string(input) != tc.want {
						t.Fatalf("accept received %q, want %q", input, tc.want)
					}
					return accepted
				default:
					t.Fatalf("unexpected helper command %q", args[0])
					return nil
				}
			}
			err := ddAttemptWithRunners(context.Background(), p, ddState{}, ddTarget{Name: "first"}, 0, codex, helper)
			if err != accepted || checks != len(tc.verdicts) || sessions != checks {
				t.Fatalf("sessions=%d checks=%d err=%v", sessions, checks, err)
			}
		})
	}
}

func TestDecompdecompLessonRequiresSmallUnlinkedFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	work, outside := t.TempDir(), t.TempDir()
	path := filepath.Join(work, "lesson.txt")
	if err := os.WriteFile(path, []byte("Signed shift"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := readSmall(path); err != nil || string(got) != "Signed shift" {
		t.Fatalf("ordinary lesson: %q, %v", got, err)
	}
	if err := os.WriteFile(path, make([]byte, 401), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSmall(path); err == nil {
		t.Fatal("accepted an oversized lesson")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "lesson.txt")
	if err := os.WriteFile(target, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := link(target, path); err != nil {
			t.Fatal(err)
		}
		if _, err := readSmall(path); err == nil {
			t.Fatal("accepted a linked lesson")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(work, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := readSmall(filepath.Join(work, "linked", "lesson.txt")); err == nil {
		t.Fatal("accepted a lesson through a linked folder")
	}
}

// The AI controls its own folder, so the check service must never follow a link out of it.
func TestCheckServiceRefusesLinks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("decompdecomp saves are Linux only")
	}
	work, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	check := filepath.Join(work, ".check")
	if err := os.Mkdir(check, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(check, "request")); err != nil {
		t.Fatal(err)
	}
	if token, ok := takeCheckRequest(work); ok {
		t.Fatalf("followed a linked request: %q", token)
	}
	if err := os.Symlink(secret, filepath.Join(check, "response")); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckResponse(work, "answer"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(secret); string(got) != "keep me" {
		t.Fatalf("wrote through a link: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(check, "response")); string(got) != "answer" {
		t.Fatalf("response: %q", got)
	}
	if err := os.Rename(check, check+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, check); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckResponse(work, "answer"); err == nil {
		t.Fatal("wrote into a linked check folder")
	}
}

func TestSandboxNeverReadsMoreThanTheCLIPackage(t *testing.T) {
	if got := cliPackage(filepath.FromSlash("/usr/bin/codex")); got != filepath.FromSlash("/usr/bin/codex") {
		t.Fatalf("system install: %s", got)
	}
	in := filepath.FromSlash("/opt/npm/lib/node_modules/@openai/codex/bin/codex.js")
	if got := cliPackage(in); got != filepath.FromSlash("/opt/npm/lib/node_modules/@openai") {
		t.Fatalf("npm install: %s", got)
	}
}
