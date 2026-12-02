//go:build !windows

package core

import (
	"os/exec"
	"syscall"
)

// DetachFromTerminal makes cmd start in a new session, without sake's
// terminal, if NoTerminal is set
func DetachFromTerminal(cmd *exec.Cmd) {
	if NoTerminal {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
}
