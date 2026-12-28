package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func isolateShift(t *testing.T) {
	t.Helper()
	oldCfg, oldData, oldState, oldLive, oldLives, oldDisk := getConfig(), dataDir, st, live, lives, diskUsed
	dataDir = t.TempDir()
	cfgMu.Lock() // a request that just ended may still be reading the settings
	cfg = Config{SetupDone: true, ConsentAt: "2026-01-01T00:00:00Z", Provider: "api", MoneyCap: 5, IdleMinutes: 30, WorkDir: dataDir, ReservePct: 25}
	cfgMu.Unlock()
	st, live, lives, diskUsed = State{WeeklyPct: -1}, Live{}, map[string]*Live{}, 0
	t.Cleanup(func() {
		cfgMu.Lock()
		cfg = oldCfg
		cfgMu.Unlock()
		dataDir, st, live, lives, diskUsed = oldData, oldState, oldLive, oldLives, oldDisk
		select {
		case <-shiftWake:
		default:
		}
	})
}

func TestManualShiftDoesNotConsultUserActivity(t *testing.T) {
	// Structural guard supplements runtime tests on headless Linux, where idle detection
	// is unavailable. Windows must not call either activity detector in the work gates.
	f, err := parser.ParseFile(token.NewFileSet(), "worker.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if name, ok := call.Fun.(*ast.Ident); ok && (name.Name == "userIdle" || name.Name == "userAIActiveWithin") {
			t.Errorf("manual work still calls activity detector %s", name.Name)
		}
		return true
	})
}

func TestManualShiftStartPauseAndLimits(t *testing.T) {
	isolateShift(t)
	if got := canWork(); got != "Shift is off" {
		t.Fatal(got)
	}
	select {
	case <-shiftWake:
	default:
	}
	startShift(1)
	select {
	case <-shiftWake:
	default:
		t.Fatal("Start did not wake scheduler")
	}
	if got := canWork(); got != "" {
		t.Fatalf("Start blocked: %s", got)
	}
	if got := stopReason(); got != "" {
		t.Fatalf("attempt blocked: %s", got)
	}
	st.SpendWeek = 5
	if got := canWork(); !strings.Contains(got, "cap") {
		t.Fatalf("cap not enforced: %s", got)
	}
	if got := stopReason(); got != "Money cap reached" {
		t.Fatal(got)
	}
	cfg.Provider, st.WeeklyPct, st.SpendWeek = "claude", 75, 0
	if got := canWork(); !strings.Contains(got, "Keeping your last 25%") {
		t.Fatalf("reserve not enforced: %s", got)
	}
	st.WeeklyPct, st.LimitUntil = -1, time.Now().Add(time.Hour)
	if got := canWork(); !strings.Contains(got, "Out of AI usage") {
		t.Fatal(got)
	}
	st.LimitUntil = time.Time{}
	stopShift("Paused manually")
	if got := canWork(); got != "Shift is off" {
		t.Fatal(got)
	}
}

func TestExistingInstallStartsPausedWithoutIdleGate(t *testing.T) {
	isolateShift(t)
	b := []byte(`{"setupDone":true,"shiftActive":true,"autoStart":true,"idleMinutes":30,"reservePct":35,"workDir":"` + filepath.ToSlash(dataDir) + `"}`)
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	loadConfig()
	c := getConfig()
	if c.ShiftActive || c.IdleMinutes != 0 {
		t.Fatalf("old config still active/idle gated: active=%v idle=%d", c.ShiftActive, c.IdleMinutes)
	}
	if !c.SetupDone || !c.AutoStart || c.ReservePct != 35 || c.WorkDir != dataDir {
		t.Fatal("migration lost existing settings")
	}
}
