//go:build !windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fakeProvider(t *testing.T, name, script string) {
	t.Helper()
	// The Linux supervisor re-execs this test binary. Keep race detection
	// enabled without charging its one-second exit sleep to each CLI probe.
	t.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
	dir := filepath.Join(toolsDir(), "bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
}

// Check the sleep process itself, independently of the launcher and its pipes.
func assertHelperStopped(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dataDir, "helper.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		t.Fatalf("invalid helper PID %q", b)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return
		}
		// In a container PID 1 may not have reaped the orphan yet.
		stat, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if strings.Contains(string(stat), ") Z ") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("helper %d survived provider cleanup", pid)
}

func TestLoginInputAndTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, provider, script string
		wantTimeout, hasHelper bool
	}{
		{"codex gets EOF", "codex", "if read -r line; then exit 1; fi", false, false},
		{"claude gets one code then EOF", "claude", `read -r line && [ "$line" = test-code ] && ! read -r extra`, false, false},
		// The child holds the output pipe open even if only the parent is killed.
		{"timeout stops child", "codex", `sleep 15 & echo $! > "$HOME/helper.pid"; echo ready; wait`, true, true},
		{"launcher exits with pipe open", "codex", `sleep 15 & echo $! > "$HOME/helper.pid"; echo ready; exit 0`, true, true},
		{"afterWait stops quiet child", "codex", `sleep 15 >/dev/null 2>&1 & echo $! > "$HOME/helper.pid"; exit 0`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateLoginUpdateGate(t)
			t.Setenv("HOME", dataDir)
			fakeProvider(t, tc.provider, tc.script)
			if err := startLoginWithTimeout(tc.provider, time.Second); err != nil {
				t.Fatal(err)
			}
			if tc.provider == "claude" {
				loginSendCode("test-code")
			}
			deadline := time.Now().Add(4 * time.Second)
			for {
				updateMu.Lock()
				active := updateActivities
				updateMu.Unlock()
				if active == 0 {
					break
				}
				if time.Now().After(deadline) {
					killTree(loginState().cmd)
					t.Fatal("sign-in still holds the update gate")
				}
				time.Sleep(10 * time.Millisecond)
			}
			s := loginState()
			if tc.wantTimeout {
				if s.Running || s.Done || !strings.Contains(s.Error, "too long") || len(s.Lines) != 1 || s.Lines[0] != "ready" {
					t.Fatalf("expected sign-in timeout after child started, got %+v", s)
				}
			} else if s.Running || !s.Done || s.Error != "" {
				t.Fatalf("sign-in did not complete on EOF: %+v", s)
			}
			if tc.hasHelper {
				assertHelperStopped(t)
			}
		})
	}
}

func TestCodexSessionRespectsEarlierDeadline(t *testing.T) {
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	t.Setenv("HOME", dataDir)
	fakeProvider(t, "codex", `
if read -r line; then exit 1; fi
sleep 10 &
echo $! > "$HOME/helper.pid"
echo '{"type":"item.completed","item":{"type":"agent_message","text":"got EOF"}}'
wait`)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	started := time.Now()
	res := runCodexConfined(ctx, dataDir, "test", "", "high", dataDir, nil)
	if res.Err != context.DeadlineExceeded || res.Text != "got EOF" || time.Since(started) > 5*time.Second {
		t.Fatalf("session did not stop with its child at the caller deadline: %+v", res)
	}
	assertHelperStopped(t)
}

func TestProviderStatusTimeout(t *testing.T) {
	old := probeTimeout
	probeTimeout = 300 * time.Millisecond
	t.Cleanup(func() { probeTimeout = old })
	for name, status := range map[string]func() ProviderStatus{"codex": codexStatus, "claude": claudeStatus} {
		t.Run(name, func(t *testing.T) {
			isolateShift(t)
			t.Setenv("HOME", dataDir)
			fakeProvider(t, name, `
if read -r line; then exit 1; fi
sleep 5 &
echo $! > "$HOME/helper.pid"
wait`)
			start := time.Now()
			if s := status(); !s.Installed || s.LoggedIn || !strings.Contains(s.Note, "timed out") || time.Since(start) > 2*time.Second {
				t.Fatalf("%s timeout after %v: %+v", name, time.Since(start), s)
			}
			assertHelperStopped(t)
			fakeProvider(t, name, "exit 1")
			if s := status(); !s.Installed || s.LoggedIn || s.Note != "" {
				t.Fatalf("%s signed out: %+v", name, s)
			}
		})
	}
}

func TestCodexLoginStatus(t *testing.T) {
	isolateShift(t)
	for script, want := range map[string]bool{
		"echo 'Not logged in'":                       false,
		"echo 'Not logged in' >&2; exit 1":           false,
		"echo 'Logged in using ChatGPT' >&2; exit 1": false,
		"echo 'Logged in using ChatGPT' >&2":         true,
		"echo 'Logged in with an API key'":           true,
	} {
		fakeProvider(t, "codex", script)
		if s := codexStatus(); !s.Installed || s.LoggedIn != want || s.Note != "" {
			t.Errorf("status for %q: %+v", script, s)
		}
	}
}

func TestClaudeRetriesFailedIsolationProbe(t *testing.T) {
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	t.Setenv("HOME", dataDir)
	flags := claudeIsolationFlags
	claudeIsolationFlags = nil
	t.Cleanup(func() { claudeIsolationFlags = flags })
	fakeProvider(t, "claude", `
if read -r line; then exit 1; fi
if [ "$1" = --help ]; then
  if [ ! -f "$HOME/retry" ]; then echo '--strict-mcp-config '; exit 1; fi
  echo '--safe-mode  isolate'
  exit 0
fi
echo started > "$HOME/work"
for arg in "$@"; do
  if [ "$arg" = --safe-mode ]; then echo '{"type":"result","result":"isolated"}'; exit 0; fi
done
exit 1`)
	run := func() RunResult { return runClaude(context.Background(), dataDir, "test", "check", "", nil) }
	if r := run(); r.Err == nil || fileExists(filepath.Join(dataDir, "work")) {
		t.Fatalf("failed help probe did not prevent work: %+v", r)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "retry"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if r := run(); r.Err != nil || r.Text != "isolated" {
		t.Fatalf("retry did not apply isolation: %+v", r)
	}
}

func TestAttemptSessionTimeout(t *testing.T) {
	old, flags := aiSessionTimeout, claudeIsolationFlags
	if old != 40*time.Minute {
		t.Fatalf("unexpected session limit %v", old)
	}
	aiSessionTimeout, claudeIsolationFlags = time.Second, nil
	t.Cleanup(func() { aiSessionTimeout, claudeIsolationFlags = old, flags })
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) {
			isolateShift(t)
			cfg.Provider, cfg.CPUPct, cfg.RAMPct = provider, 50, 25
			t.Setenv("HOME", dataDir)
			fakeProvider(t, provider, `
if read -r line; then exit 1; fi
if [ "$1" = --help ]; then echo "--safe-mode  isolate"; exit 0; fi
echo changed > test.c
sleep 10 &
echo $! > "$HOME/helper.pid"
wait`)
			p := Project{ID: "timeout"}
			target := FnInfo{Unit: "unit", Name: "target", Source: "test.c", Match: 50}
			key := "timeout|unit|target"
			st.Tried = map[string]int{key: 1}
			startShift(1)
			if !getConfig().ShiftActive {
				t.Fatal("shift did not start")
			}
			start := time.Now()
			if err := attempt(context.Background(), p, &Report{}, target); err != nil {
				t.Fatal(err)
			}
			if time.Since(start) > 5*time.Second || getConfig().ShiftActive || len(st.Pieces) != 1 {
				t.Fatal("session deadline did not pause the shift promptly")
			}
			assertHelperStopped(t)
			pc := st.Pieces[0]
			if pc.Status != "tricky" || !strings.Contains(pc.Note, "too long") || pc.Match != target.Match ||
				pc.Attempts != 1 || st.Tried[key] != 1 {
				t.Fatalf("timed out attempt counted or misreported: %+v, tried %v", pc, st.Tried)
			}
			if !fileExists(filepath.Join(srcDir(p.ID), target.Source)) || fileExists(filepath.Join(projDir(p.ID), "stage")) ||
				fileExists(verifyDir(p.ID)) || fileExists(acceptedDir(p.ID)) {
				t.Fatal("expected the candidate only in the AI's working copy")
			}
		})
	}
}
