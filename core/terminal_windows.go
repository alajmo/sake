//go:build windows

package core

import "os/exec"

// DetachFromTerminal does nothing on Windows
func DetachFromTerminal(cmd *exec.Cmd) {}
