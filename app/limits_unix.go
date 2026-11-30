//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func prepareCmdOS(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// afterStart is a no-op on unix; limits are applied by the wrapper.
func afterStart(cmd *exec.Cmd) {}

// afterWait ends anything the process left running in its group.
func afterWait(cmd *exec.Cmd) { killTree(cmd) }

func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
