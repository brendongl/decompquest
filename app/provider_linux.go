package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// A process group cannot contain a helper that calls setsid. Re-exec this
// binary as a subreaper for one provider only, never the whole dashboard.
func init() {
	if len(os.Args) >= 3 && os.Args[0] == providerSupervisor {
		os.Exit(superviseProvider())
	}
}

func superviseProvider() int {
	// init runs on the main OS thread, which also adopts orphaned children.
	const children = "/proc/thread-self/children"
	if unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) != nil {
		return 1
	}
	if b, err := os.ReadFile(children); err != nil || len(b) != 0 {
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGPIPE)
	defer cancel()
	cmd := treeCmd(ctx, os.Args[1], os.Args[3:]...)
	cmd.Args[0] = os.Args[2]
	cmd.Stdin = os.Stdin
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 1
	}
	stderr, err := cmd.StderrPipe()
	if err != nil || cmd.Start() != nil {
		return 1
	}
	// Preserve output from helpers until EOF or cancellation, even if the
	// original launcher has already exited.
	stop := context.AfterFunc(ctx, func() {
		stdout.Close()
		stderr.Close()
	})
	done := make(chan struct{}, 2)
	forward := func(dst *os.File, src io.Reader) {
		if _, err := io.Copy(dst, src); err != nil {
			cancel()
		}
		done <- struct{}{}
	}
	go forward(os.Stdout, stdout)
	go forward(os.Stderr, stderr)
	<-done
	<-done
	stop()
	err = cmd.Wait()
	// Each killed generation exposes the next. These are our own unreaped
	// children, so their PIDs cannot be reused under us.
	for {
		b, readErr := os.ReadFile(children)
		if readErr != nil {
			return 1
		}
		for _, field := range strings.Fields(string(b)) {
			pid, parseErr := strconv.Atoi(field)
			if parseErr != nil || pid <= 1 {
				return 1
			}
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		_, waitErr := syscall.Wait4(-1, nil, 0, nil)
		if waitErr == syscall.ECHILD {
			break
		}
		if waitErr != nil && waitErr != syscall.EINTR {
			return 1
		}
	}
	if err != nil || ctx.Err() != nil {
		return 1
	}
	return 0
}
