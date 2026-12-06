//go:build windows
// +build windows

package run

import (
	"errors"
	"os/exec"
	"strconv"
	"syscall"

	"github.com/alajmo/sake/core/dao"
)

// proxyShell returns what runs a ProxyCommand: cmd, given the command line as
// it is, as Go would quote the quotes in the command, which cmd doesn't read.
// With /S, cmd strips only the quotes around the command, so one that starts
// with a quote keeps it.
func proxyShell(command string) *exec.Cmd {
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /S /C "` + command + `"`}
	return cmd
}

// setOwnProcessGroup does nothing on Windows
func setOwnProcessGroup(cmd *exec.Cmd) {}

// stopProcessGroup ends cmd and the processes it started, at once: killing
// only cmd would leave them holding its output pipes, so its run wouldn't end
func stopProcessGroup(cmd *exec.Cmd, reaped <-chan struct{}) (wait func()) {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	if err := kill.Run(); err != nil {
		_ = cmd.Process.Kill()
	}
	return func() {}
}

// SSHToServer fails on Windows, which can't replace the current process with
// ssh, so `sake ssh` and `attach: true` don't report a session that never ran
func SSHToServer(server dao.Server, disableVerifyHost bool, knownHostFile string, sshConfigFile string) error {
	return errors.New("ssh to a server is not supported on Windows")
}

// ExecTTY fails on Windows, which can't replace the current process
func ExecTTY(cmd string, envs []string, workDir string) error {
	return errors.New("tty tasks are not supported on Windows")
}

// relativePathPrefixes mark a shell argument as an explicitly relative path.
var relativePathPrefixes = []string{"./", "../", `.\`, `..\`}

// checkDirAccess returns an error if dir can't be entered. Windows has no
// search permission to check up front.
func checkDirAccess(dir string) error {
	return nil
}
