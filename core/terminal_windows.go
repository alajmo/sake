//go:build windows

package core

import "os/exec"

// detach does nothing on Windows, where canceling cmd's context kills cmd
func detach(cmd *exec.Cmd) {}

// killGroup kills cmd
func killGroup(cmd *exec.Cmd) {
	_ = cmd.Process.Kill()
}
