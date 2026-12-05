//go:build !windows

package core

import (
	"os/exec"
	"syscall"
)

// detach makes cmd start in a new session, without sake's terminal, and
// makes canceling its context kill its process group
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		killGroup(cmd)
		return nil
	}
}

// killGroup kills the process group of cmd, started with detach
func killGroup(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
