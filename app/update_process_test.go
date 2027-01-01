package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUpdateRestoresDashboardForRestartAndRollback(t *testing.T) {
	open, closed := true, false
	for _, tc := range []struct {
		args   []string
		window *bool
		want   []string
	}{
		{[]string{"--background"}, &open, nil},
		{[]string{"--background"}, &closed, []string{"--background"}},
		{nil, &closed, []string{"--background"}},
		{[]string{"--background"}, nil, []string{"--background"}},
		{[]string{"--data", "--background", "-background=true", "--port=6789", "--no-window"}, &open,
			[]string{"--data", "--background", "--port=6789", "--no-window"}},
	} {
		job := updateJob{Args: tc.args, WindowOpen: tc.window}
		if got := job.restartArgs(); !slices.Equal(got, tc.want) {
			t.Fatalf("restart %q: got %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestUpdateJobPathConfinement(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "decompquest-updater-test")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(dir, "candidate")
	if err := os.WriteFile(candidate, []byte("candidate"), 0600); err != nil {
		t.Fatal(err)
	}
	job := updateJob{Executable: filepath.Join(root, "app"), Candidate: candidate, ParentPID: os.Getpid() + 100, Nonce: strings.Repeat("ab", 32)}
	if err := validateUpdateJob(job, dir); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*updateJob)
	}{
		{"foreign executable", func(j *updateJob) { j.Executable = filepath.Join(root, "outside", "app") }},
		{"foreign candidate", func(j *updateJob) { j.Candidate = filepath.Join(root, "outside") }},
		{"bad nonce", func(j *updateJob) { j.Nonce = "no" }},
		{"self parent", func(j *updateJob) { j.ParentPID = os.Getpid() }},
		{"nested helper", func(j *updateJob) { j.Args = []string{"--decompquest-update-helper"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := job
			tc.mutate(&bad)
			if validateUpdateJob(bad, dir) == nil {
				t.Fatal("unsafe job accepted")
			}
		})
	}
}

func TestUpdateJobRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "decompquest-updater-test")
	os.Mkdir(dir, 0700)
	target := filepath.Join(root, "real")
	os.WriteFile(target, []byte("candidate"), 0600)
	link := filepath.Join(dir, "candidate")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	job := updateJob{Executable: filepath.Join(root, "app"), Candidate: link, ParentPID: os.Getpid() + 100, Nonce: strings.Repeat("ab", 32)}
	if validateUpdateJob(job, dir) == nil {
		t.Fatal("symlink candidate accepted")
	}
}

func TestUpdateParentWaitCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := waitUpdateParent(ctx, os.Getpid()); err == nil {
		t.Fatal("running parent considered exited")
	}
}

func TestUpdateEnvironmentDoesNotReuseHandshake(t *testing.T) {
	got := cleanUpdateEnvironment([]string{"PATH=test", "DECOMPQUEST_UPDATE_READY=bad", "DECOMPQUEST_UPDATE_NONCE=old"})
	if len(got) != 1 || got[0] != "PATH=test" {
		t.Fatalf("unexpected environment: %v", got)
	}
}

func TestUpdateStartupRejectsWrongVersion(t *testing.T) {
	t.Setenv("DECOMPQUEST_UPDATE_READY", filepath.Join(t.TempDir(), "ready"))
	t.Setenv("DECOMPQUEST_UPDATE_NONCE", strings.Repeat("ab", 32))
	t.Setenv("DECOMPQUEST_UPDATE_VERSION", "v999999.0.0")
	if confirmUpdateStartup() == nil {
		t.Fatal("wrong version confirmed")
	}
}

// The subprocess exercises the exact real process launcher and ready-file
// protocol without touching a live app, network, credentials or game files.
func TestUpdateHandshakeChild(t *testing.T) {
	if os.Getenv("DECOMPQUEST_UPDATE_VERSION") != "v0.0.0-handshake-test" {
		return
	}
	mode := ""
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "handshake-mode=") {
			mode = strings.TrimPrefix(arg, "handshake-mode=")
		}
	}
	if mode == "exit" {
		os.Exit(0)
	}
	if mode == "ready" {
		if err := os.WriteFile(os.Getenv("DECOMPQUEST_UPDATE_READY"), []byte(os.Getenv("DECOMPQUEST_UPDATE_NONCE")), 0600); err != nil {
			os.Exit(2)
		}
	}
	if mode == "wrong" {
		_ = os.WriteFile(os.Getenv("DECOMPQUEST_UPDATE_READY"), []byte(strings.Repeat("0", 64)), 0600)
	}
	time.Sleep(time.Second)
	os.Exit(0)
}

func TestUpdateRealProcessHandshake(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ready", "exit", "wrong", "silent"} {
		t.Run(mode, func(t *testing.T) {
			job := updateJob{Executable: exe, Args: []string{"-test.run=^TestUpdateHandshakeChild$", "--", "handshake-mode=" + mode}, Nonce: strings.Repeat("ab", 32)}
			err := startUpdatedApp(job, updateManifest{Version: "v0.0.0-handshake-test"}, filepath.Join(t.TempDir(), "ready"), 600*time.Millisecond)
			if (err == nil) != (mode == "ready") {
				t.Fatalf("mode=%s err=%v", mode, err)
			}
		})
	}
}
