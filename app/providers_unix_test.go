//go:build !windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeProvider(t *testing.T, name, script string) {
	t.Helper()
	dir := filepath.Join(toolsDir(), "bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestLoginInputAndTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, provider, script string
		wantTimeout            bool
	}{
		{"codex gets EOF", "codex", "if read -r line; then exit 1; fi", false},
		{"claude gets one code then EOF", "claude", `read -r line && [ "$line" = test-code ] && ! read -r extra`, false},
		// The child holds the output pipe open even if only the parent is killed.
		{"timeout stops child", "codex", "sleep 15 & echo ready; wait", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateLoginUpdateGate(t)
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
echo '{"type":"item.completed","item":{"type":"agent_message","text":"got EOF"}}'
wait`)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	started := time.Now()
	res := runCodexConfined(ctx, dataDir, "test", "", "high", dataDir, nil)
	if res.Err != context.DeadlineExceeded || res.Text != "got EOF" || time.Since(started) > 5*time.Second {
		t.Fatalf("session did not stop with its child at the caller deadline: %+v", res)
	}
}
