//go:build !windows
// +build !windows

package run

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/alajmo/sake/core/dao"
)

// func SSHToServer(host string, user string, port uint16, bastion string, disableVerifyHost bool, knownHostFile string) error {
func SSHToServer(server dao.Server, disableVerifyHost bool, knownHostFile string, sshConfigFile string) error {
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}

	err = unix.Exec(sshBin, sshArgs(server, disableVerifyHost, knownHostFile, sshConfigFile), os.Environ())
	if err != nil {
		return err
	}

	return nil
}

// sshArgs returns the arguments to ssh to connect to a server. ssh reads the
// ssh config sake does, so a jump host given by its alias is found there.
func sshArgs(server dao.Server, disableVerifyHost bool, knownHostFile string, sshConfigFile string) []string {
	sshConnStr := fmt.Sprintf("%s@%s", server.User, server.Host)

	args := []string{"ssh", "-t", sshConnStr, "-p", fmt.Sprintf("%d", server.Port)}
	if sshConfigFile != "" {
		args = append(args, "-F", sshConfigFile)
	}
	if disableVerifyHost {
		args = append(args, "-o", "StrictHostKeyChecking=no")
	} else {
		args = append(args, "-o", fmt.Sprintf("UserKnownHostsFile=%s", knownHostFile))
	}

	if server.IdentityFile != nil && *server.IdentityFile != "" {
		args = append(args, "-i", *server.IdentityFile)
	}

	// ssh gets the server by its HostName, so it doesn't read the ProxyCommand
	// of the server's own section: ssh expands its tokens
	if len(server.Bastions) > 0 {
		args = append(args, "-J", jumpHosts(server.Bastions))
	} else if server.ProxyCommand != "" {
		args = append(args, "-o", "ProxyCommand="+server.ProxyCommand)
	}

	return args
}

// relativePathPrefixes mark a shell argument as an explicitly relative path.
var relativePathPrefixes = []string{"./", "../"}

// checkDirAccess returns an error if dir can't be entered. The kernel does the
// check, so ACLs count. It uses the real user and group, which are the ones
// chdir uses unless sake runs setuid or setgid. Only then check the effective
// IDs (AT_EACCESS): on older kernels, or where seccomp blocks faccessat2, x/sys
// falls back to checking the mode bits itself, which ignores ACLs.
func checkDirAccess(dir string) error {
	if unix.Geteuid() != unix.Getuid() || unix.Getegid() != unix.Getgid() {
		return unix.Faccessat(unix.AT_FDCWD, dir, unix.X_OK, unix.AT_EACCESS)
	}
	return unix.Access(dir, unix.X_OK)
}

// ExecTTY replaces the current process with `cmd`, run in workDir (if set).
// It only returns if the command couldn't be started, and then leaves the
// working directory of sake unchanged.
func ExecTTY(cmd string, envs []string, workDir string) error {
	shell := "bash"
	foundShell, found := os.LookupEnv("SHELL")
	if found {
		shell = foundShell
	}

	if err := checkDir(workDir); err != nil {
		return err
	}

	// Changing directory affects the whole process, so block local commands
	// from starting (they take the read lock) until Exec has replaced it.
	cwdMu.Lock()
	defer cwdMu.Unlock() // Only runs if Exec fails

	// Resolve the shell before changing directory, so a relative $SHELL
	// resolves from where sake was started.
	execBin, err := exec.LookPath(shell)
	if err != nil {
		return err
	}
	execBin = absFromCwd(execBin)

	userEnv := os.Environ()
	if workDir != "" {
		// The previous directory is only needed to go back if Exec fails, so
		// still run the task when sake was started from a deleted directory.
		prevDir, getwdErr := os.Getwd()
		if err := os.Chdir(workDir); err != nil {
			return err
		}
		if getwdErr == nil {
			defer func() { _ = os.Chdir(prevDir) }() // Only runs if Exec fails
		}

		// Keep the path as written, e.g. through a symlink
		userEnv = overrideEnv(userEnv, []string{"PWD=" + workDir})
	}
	userEnv = overrideEnv(userEnv, envs)

	return unix.Exec(execBin, []string{shell, "-c", cmd}, userEnv)
}

// proxyShell returns what runs a ProxyCommand: the user's shell, as ssh does
func proxyShell(command string) *exec.Cmd {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return exec.Command(shell, "-c", command)
}

// setOwnProcessGroup makes cmd start in its own process group, which
// stopProcessGroup stops, with the processes cmd starts. It's also a new
// session, without a terminal: a command in another process group that reads
// sake's terminal would be stopped (SIGTTIN), so the run would never end. A
// command that asks for input on the terminal, such as sudo, fails instead.
func setOwnProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// killGrace is how long (a time.Duration) a process group gets to end after
// SIGTERM, before it gets SIGKILL. It's atomic, as tests change it while
// stops of earlier tests may still read it.
var killGrace atomic.Int64

func init() {
	killGrace.Store(int64(3 * time.Second))
}

// stopProcessGroup ends the process group of cmd, started with
// setOwnProcessGroup: SIGTERM, and SIGKILL if it's still there after
// killGrace. reaped is closed once cmd is waited for. It returns at once,
// with a function that waits for the SIGKILL, or the group to end.
func stopProcessGroup(cmd *exec.Cmd, reaped <-chan struct{}) (wait func()) {
	pgid := cmd.Process.Pid
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	// A stopped process gets the signal once it continues
	_ = syscall.Kill(-pgid, syscall.SIGCONT)

	grace := time.Duration(killGrace.Load())
	deadline := time.Now().Add(grace)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Until cmd is reaped, it's in the group (as a zombie), so the group
		// can't end before
		select {
		case <-reaped:
		case <-time.After(grace):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			waitReaped(reaped)
			return
		}
		for ; time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			// The group is gone
			if syscall.Kill(-pgid, 0) != nil {
				return
			}
		}
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		waitReaped(reaped)
	}()
	return func() { <-done }
}

// waitReaped waits for a killed command to be waited for, so it's gone, not a
// zombie, but not for long, as a process in an uninterruptible state stays
func waitReaped(reaped <-chan struct{}) {
	select {
	case <-reaped:
	case <-time.After(time.Second):
	}
}

// overrideEnv returns env with the variables of overrides added, in place of
// the ones env has with the same name. Exec doesn't dedupe its env, and
// getenv returns the first, which would be the user's value.
func overrideEnv(env []string, overrides []string) []string {
	names := make(map[string]bool, len(overrides))
	for _, e := range overrides {
		name, _, _ := strings.Cut(e, "=")
		names[name] = true
	}
	env = slices.DeleteFunc(slices.Clone(env), func(e string) bool {
		name, _, _ := strings.Cut(e, "=")
		return names[name]
	})
	return append(env, overrides...)
}
