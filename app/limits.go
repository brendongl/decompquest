package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

// Limits the user set in the wizard, resolved to absolute numbers.
type Limits struct {
	Cores    int    // max parallel jobs
	CPUPct   int    // % of the whole machine
	RAMBytes uint64 // hard memory cap
}

func currentLimits() Limits {
	c := getConfig()
	cores := effectiveCPUs() * c.CPUPct / 100
	if cores < 1 {
		cores = 1
	}
	return Limits{Cores: cores, CPUPct: c.CPUPct, RAMBytes: totalRAM() * uint64(c.RAMPct) / 100}
}

// limitedCmd builds a command that runs inside the user's CPU/RAM limits.
// Linux: a systemd user scope (kernel-enforced). Windows: a Job object (see limits_windows.go).
// macOS: lower priority + fewer parallel jobs (macOS has no per-app memory cap).
// Every limited process shares this slice, so several at once stay within one allowance.
const workSlice = "decompquest.slice"

func capWorkSlice() {
	if runtime.GOOS != "linux" || !hasSystemdUser() {
		return
	}
	l := currentLimits()
	args := []string{"--user", "set-property", "--runtime", workSlice, fmt.Sprintf("CPUQuota=%d%%", l.CPUPct*effectiveCPUs())}
	if l.RAMBytes > 256<<20 {
		args = append(args, fmt.Sprintf("MemoryMax=%d", l.RAMBytes))
	}
	if err := newCmd("systemctl", args...).Run(); err != nil {
		logf("could not cap %s: %v", workSlice, err)
	}
}

func limitedCmd(ctx context.Context, dir string, env []string, name string, args ...string) *exec.Cmd {
	l := currentLimits()
	var cmd *exec.Cmd
	if runtime.GOOS == "linux" && hasSystemdUser() {
		full := []string{"--user", "--scope", "--quiet", "--collect", "--slice=" + workSlice,
			fmt.Sprintf("--property=CPUQuota=%d%%", l.CPUPct*effectiveCPUs())}
		if l.RAMBytes > 256<<20 { // unknown RAM (0) must never become "MemoryMax=0"
			full = append(full, fmt.Sprintf("--property=MemoryMax=%d", l.RAMBytes))
		}
		full = append(full, name)
		cmd = treeCmd(ctx, "systemd-run", append(full, args...)...)
	} else if runtime.GOOS != "windows" {
		// macOS, and Linux without a systemd user session (Docker, WSL): lower priority + fewer jobs
		cmd = treeCmd(ctx, "nice", append([]string{"-n", "15", name}, args...)...)
	} else {
		cmd = treeCmd(ctx, name, args...)
	}
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), toolEnv()...), env...)
	cmd.Env = append(cmd.Env, fmt.Sprintf("SPARECYCLES_JOBS=%d", l.Cores))
	return cmd
}

func treeCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	// Pausing must stop the whole tree (ninja, compilers, the agent's tools), not just the top process.
	cmd.Cancel = func() error { killTree(cmd); return nil }
	cmd.WaitDelay = 10 * time.Second
	prepareCmdOS(cmd)
	return cmd
}

var (
	systemdOnce sync.Once
	systemdOK   bool
)

func hasSystemdUser() bool {
	systemdOnce.Do(func() {
		systemdOK = runtime.GOOS == "linux" && newCmd("systemd-run", "--user", "--scope", "--quiet", "--collect", "true").Run() == nil
	})
	return systemdOK
}

func limitMethod() string {
	switch {
	case os.Getenv("SPARECYCLES_CONTAINER") == "1":
		return "hard CPU/RAM caps must be set in Docker; this app setting controls build jobs, not Docker's limits"
	case runtime.GOOS == "linux" && hasSystemdUser():
		return "enforced by Linux (systemd)"
	case runtime.GOOS == "windows":
		return "enforced by Windows (job object)"
	default:
		return "fewer parallel jobs + low priority"
	}
}
