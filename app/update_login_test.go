package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func isolateLoginUpdateGate(t *testing.T) {
	t.Helper()
	isolateShift(t)
	loginMu.Lock()
	oldLogin := login
	login = nil
	loginMu.Unlock()
	updateMu.Lock()
	oldState, oldCount := updateState, updateActivities
	updateState = desktopUpdateStatus{}
	updateActivities = 0
	updateMu.Unlock()
	t.Cleanup(func() {
		loginMu.Lock()
		login = oldLogin
		loginMu.Unlock()
		updateMu.Lock()
		updateState, updateActivities = oldState, oldCount
		updateMu.Unlock()
	})
}

func TestLoginUpdateGateRejectsBeforeProviderLookup(t *testing.T) {
	isolateLoginUpdateGate(t)
	updateMu.Lock()
	updateState.Installing = true
	updateMu.Unlock()
	if err := startLogin("codex"); err == nil {
		t.Fatal("login started during update")
	}
	updateMu.Lock()
	n := updateActivities
	updateMu.Unlock()
	if n != 0 {
		t.Fatal("rejected login leaked activity")
	}
}

func TestLoginUpdateGateFailureReleasesReference(t *testing.T) {
	isolateLoginUpdateGate(t)
	if err := startLogin("not-a-provider"); err == nil {
		t.Fatal("invalid provider accepted")
	}
	updateMu.Lock()
	n := updateActivities
	updateMu.Unlock()
	if n != 0 {
		t.Fatal("failed login leaked activity")
	}
}

func TestLoginUpdateGateRetainedUntilProcessExit(t *testing.T) {
	isolateLoginUpdateGate(t)
	// Change AI saves the provider before the CLI is ready. The first dashboard
	// check fails and starts the normal cooldown.
	oldReader, last := readCodexUsage, quotaLastAuto
	t.Cleanup(func() { readCodexUsage, quotaLastAuto = oldReader, last })
	quotaLastAuto = time.Time{}
	calls := 0
	readCodexUsage = func(context.Context) (accountQuota, error) {
		calls++
		if calls == 1 {
			return accountQuota{}, errors.New("not signed in")
		}
		return accountQuota{ObservedAt: time.Now(), WeeklyPercent: 31}, nil
	}
	withConfig(func(c *Config) { c.Provider = "claude" })
	freshenUsage()
	if calls != 0 {
		t.Fatal("checked ChatGPT before changing provider")
	}
	withConfig(func(c *Config) { c.Provider = "codex" })
	freshenUsage()
	freshenUsage()
	if calls != 1 {
		t.Fatalf("expected one failed check before login, got %d", calls)
	}
	// Build an isolated fake CLI that does no login/network work. Actual Codex
	// and its credentials are never consulted because the local tool wins lookup.
	src := filepath.Join(dataDir, "fake.go")
	if err := os.WriteFile(src, []byte("package main\nimport \"time\"\nfunc main(){time.Sleep(350*time.Millisecond)}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(toolsDir(), "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(binDir, exe("codex")), src)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fake CLI build: %v %s", err, b)
	}
	if err := startLogin("codex"); err != nil {
		t.Fatal(err)
	}
	updateMu.Lock()
	active := updateActivities
	updateMu.Unlock()
	if active != 1 {
		t.Fatalf("login did not retain reference: %d", active)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		updateMu.Lock()
		active = updateActivities
		updateMu.Unlock()
		if active == 0 {
			if !loginState().Done {
				t.Fatal("login reference ended before completion")
			}
			startShift(0)
			tick()
			if why := canWork(); calls != 2 || why != "" {
				t.Fatalf("sign-in left the shift waiting: %d checks, %q", calls, why)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("login completion leaked its update activity reference")
}

func TestLoginOversizedOutputReleasesUpdateGate(t *testing.T) {
	isolateLoginUpdateGate(t)
	src := filepath.Join(dataDir, "oversized.go")
	// A single oversized line used to stop the scanner while the child's pipe
	// writer remained blocked. Keep the fake child alive to prove cancellation.
	code := "package main\nimport(\"fmt\";\"strings\";\"time\")\nfunc main(){fmt.Print(strings.Repeat(\"x\",300<<10));time.Sleep(30*time.Second)}\n"
	if err := os.WriteFile(src, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(toolsDir(), "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(binDir, exe("codex")), src)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fake CLI build: %v %s", err, b)
	}
	if err := startLogin("codex"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		updateMu.Lock()
		active := updateActivities
		updateMu.Unlock()
		if active == 0 {
			s := loginState()
			if s.Running || s.Done || s.Error == "" {
				t.Fatalf("oversized output did not end as a failed login: %+v", s)
			}
			if len(s.Lines) != 0 {
				t.Fatal("oversized line was retained")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Best-effort cleanup if a future regression lets the fake process survive.
	loginMu.Lock()
	child := login.cmd
	loginMu.Unlock()
	killTree(child)
	t.Fatal("oversized output left login running or leaked its update reference")
}
