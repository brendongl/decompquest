package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsPowerShellWorksWhenStartedFromPowerShell7(t *testing.T) {
	t.Setenv("PSModulePath", `C:\Program Files\PowerShell\7\Modules`)
	out, err := newCmd("powershell", "-NoProfile", "-Command", "Get-FileHash $env:SystemRoot\\win.ini | Out-Null; 'fine'").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "fine") || strings.Contains(string(out), "not recognized") {
		t.Fatalf("%v: %s", err, out)
	}
}

// Pausing must end the whole tree, including programs started by programs we started.
func TestCancelEndsTheWholeProcessTree(t *testing.T) {
	isolateShift(t)
	marker := filepath.Join(t.TempDir(), "still-running")
	ctx, cancel := context.WithCancel(context.Background())
	cmd := limitedCmd(ctx, t.TempDir(), nil, "cmd", "/d", "/c", "cmd /d /c ping -n 4 127.0.0.1 >nul & echo late>"+marker)
	time.AfterFunc(time.Second, cancel)
	started := time.Now()
	if _, err := runCaptured(cmd); err == nil {
		t.Fatal("cancelled command reported success")
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Fatalf("cancelling took %s", took)
	}
	time.Sleep(4 * time.Second)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a leftover child kept running after the pause")
	}
}

func TestUsageCountsRunningWork(t *testing.T) {
	isolateShift(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := limitedCmd(ctx, t.TempDir(), nil, "powershell", "-NoProfile", "-Command", "$e=(Get-Date).AddSeconds(8); while((Get-Date) -lt $e){}")
	done := make(chan struct{})
	go func() { defer close(done); _, _ = runCaptured(cmd) }()
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		if cpu, rss := procUsage(activePIDs()); cpu > 0 && rss > 1<<20 {
			cancel()
			<-done
			return
		}
		time.Sleep(1100 * time.Millisecond)
	}
	t.Fatal("busy work showed as no CPU or memory use")
}

func TestRepeatedWindowLookupReusesCallback(t *testing.T) {
	// More lookups than the process-wide pool of Windows callbacks.
	for i := 0; i < 2500; i++ {
		if findAppWindow() != 0 {
			t.Fatal("found a dashboard without launching a browser")
		}
	}
}

func TestShortcutOpensItsTarget(t *testing.T) {
	target, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "Dé Quest.lnk")
	if err := createShortcut(link, target); err != nil {
		t.Fatal(err)
	}
	out, err := newCmd("powershell", "-NoProfile", "-Command", "(New-Object -ComObject WScript.Shell).CreateShortcut('"+link+"').TargetPath").Output()
	if err != nil || !strings.EqualFold(strings.TrimSpace(string(out)), target) {
		t.Fatalf("shortcut opens %q, want %q (%v)", out, target, err)
	}
}

func TestRenameWaitsForAFileThatIsBrieflyOpen(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "old")
	for _, p := range []string{from, to} {
		if err := os.WriteFile(p, []byte(filepath.Base(p)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	held, err := os.Open(to) // Go opens without delete sharing, like most programs
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(700*time.Millisecond, func() { held.Close() })
	if err := renameOver(from, to); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(to); string(b) != "new" {
		t.Fatalf("got %q", b)
	}
}
