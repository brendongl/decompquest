package main

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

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
