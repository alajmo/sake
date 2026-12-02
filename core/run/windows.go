//go:build windows
// +build windows

package run

import (
	"os/exec"

	"github.com/alajmo/sake/core/dao"
)

// setOwnProcessGroup does nothing on Windows
func setOwnProcessGroup(cmd *exec.Cmd) {}

// stopProcessGroup ends cmd, but not the processes it started
func stopProcessGroup(cmd *exec.Cmd, reaped <-chan struct{}) (wait func()) {
	_ = cmd.Process.Kill()
	return func() {}
}

func SSHToServer(server dao.Server, disableVerifyHost bool, knownHostFile string) error {
	return nil
}

func ExecTTY(cmd string, envs []string, workDir string) error {
	return nil
}

// relativePathPrefixes mark a shell argument as an explicitly relative path.
var relativePathPrefixes = []string{"./", "../", `.\`, `..\`}

// checkDirAccess returns an error if dir can't be entered. Windows has no
// search permission to check up front.
func checkDirAccess(dir string) error {
	return nil
}
