package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestQuotaTimeoutWithRetainedStdout(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs setsid")
	}
	staleCodexUsage(t)
	bin := filepath.Join(toolsDir(), "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nread request\nsetsid sleep 6 & sleep 60\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	quotaRefreshing = true
	start := time.Now()
	_, _, err := checkCodexUsage(ctx)
	if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) > 5*time.Second || quotaRefreshing || updateActivities != 0 {
		t.Fatalf("usage check did not release the scheduler and update gate: %v after %s", err, time.Since(start))
	}
	quotaLastAuto = time.Now().Add(-16 * time.Minute)
	readCodexUsage = func(context.Context) (accountQuota, error) {
		return accountQuota{ObservedAt: time.Now(), WeeklyPercent: 40}, nil
	}
	freshenUsage()
	if st.WeeklyPct != 40 {
		t.Fatal("usage reading did not recover")
	}
}

func TestHungSessionIsStopped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs setsid")
	}
	old := maxSession
	maxSession = 300 * time.Millisecond
	t.Cleanup(func() { maxSession = old })
	run := func(script string) (r RunResult, lines int, took time.Duration) {
		cmd := newCmd("sh", "-c", script)
		cmd.WaitDelay = time.Second
		start := time.Now()
		streamJSON(cmd, &r, nil, func(map[string]any) { lines++ })
		return r, lines, time.Since(start)
	}
	// The helper leaves the process group and keeps the output open, so killing the group alone would not end it.
	r, lines, took := run(`echo '{"a":1}'; setsid sleep 6 & sleep 60`)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "still running after 300ms") || lines != 1 || took > 5*time.Second {
		t.Fatalf("err=%v lines=%d took=%v", r.Err, lines, took)
	}
	if r, lines, _ := run(`echo '{"a":1}'; echo '{"a":2}'`); r.Err != nil || lines != 2 {
		t.Fatalf("an ordinary session: err=%v lines=%d", r.Err, lines)
	}
}
