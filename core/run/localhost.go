package run

import (
	"errors"
	"fmt"
	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Client is a wrapper over the SSH connection/Sessions.
type LocalhostClient struct {
	Name string
	User string
	Host string
	Port uint16

	// OwnProcessGroup starts commands in their own process group, which
	// StopLocalCommands stops (see Run.OwnProcessGroups)
	OwnProcessGroup bool

	// Canceler stops the commands, which run in their own process group, when
	// their run is canceled [optional]
	Canceler *Canceler

	Sessions []LocalSession
}

// ownGroupCmds are the running commands started in their own process group,
// with a channel that's closed once each is reaped
var ownGroupCmds = struct {
	sync.Mutex
	cmds    map[*exec.Cmd]chan struct{}
	stopped bool // StopLocalCommands ran, as sake is quitting
}{cmds: make(map[*exec.Cmd]chan struct{})}

// StopLocalCommands stops the running local commands that were started in
// their own process group, with the processes they started, and returns once
// they're gone or killed. As sake is quitting, no more such commands start.
// It also stops the commands evaluating $(...) values without the terminal.
func StopLocalCommands() {
	core.StopCommands()

	ownGroupCmds.Lock()
	ownGroupCmds.stopped = true
	var waits []func()
	for cmd, reaped := range ownGroupCmds.cmds {
		waits = append(waits, stopProcessGroup(cmd, reaped))
	}
	ownGroupCmds.Unlock()

	// sake exits next, so wait for the SIGKILL of commands that don't end on
	// SIGTERM
	for _, wait := range waits {
		wait()
	}
}

// startOwnGroup starts cmd, in its own process group, unless sake is quitting.
// reaped is to be closed once cmd is waited for.
func startOwnGroup(cmd *exec.Cmd, reaped chan struct{}) error {
	ownGroupCmds.Lock()
	defer ownGroupCmds.Unlock()
	if ownGroupCmds.stopped {
		return errors.New("sake is quitting")
	}

	setOwnProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	ownGroupCmds.cmds[cmd] = reaped
	return nil
}

type LocalSession struct {
	stdin   io.WriteCloser
	cmd     *exec.Cmd
	stdout  io.Reader
	stderr  io.Reader
	running bool

	// Forgets the command in the run's Canceler, once it's done
	forgetCancel func()
	// Closed once the command is waited for
	reaped chan struct{}
}

func (c *LocalhostClient) Connect(dialer SSHDialFunc, _ bool, _ string, _ uint, mu *sync.Mutex) *ErrConnect {
	return nil
}

func (c *LocalhostClient) Run(i int, env []string, workDir string, shell string, cmdStr string) error {
	var err error

	if c.Sessions[i].running {
		return fmt.Errorf("command already running")
	}

	userEnv := os.Environ()

	if shell == "" {
		shell = dao.DEFAULT_SHELL
	}

	if err := checkDir(workDir); err != nil {
		return err
	}

	// Hold the read lock while resolving relative paths and starting, so a tty
	// task changing the process's directory can't affect either.
	cwdMu.RLock()
	defer cwdMu.RUnlock()

	// The program and its arguments are resolved from cmd.Dir, so make relative
	// paths absolute to resolve them from where sake was started.
	args := strings.SplitN(shell, " ", 2)
	shellProgram := args[0]
	if filepath.Base(shellProgram) != shellProgram {
		shellProgram = absFromCwd(shellProgram)
	}
	shellArgs := args[1:]
	for j := range shellArgs {
		if isRelativePathArg(shellArgs[j]) {
			shellArgs[j] = absFromCwd(shellArgs[j])
		}
	}
	shellArgs = append(shellArgs, cmdStr)

	cmd := exec.Command(shellProgram, shellArgs...)
	// Set the directory on the process rather than prefixing the command with
	// `cd`, so a missing directory fails the command and non-POSIX shells work.
	// PWD is set so shells keep the path as written, e.g. through a symlink.
	cmd.Dir = workDir
	if workDir != "" {
		userEnv = append(userEnv, "PWD="+workDir)
	}
	cmd.Env = append(userEnv, env...)
	c.Sessions[i].cmd = cmd

	c.Sessions[i].stdout, err = cmd.StdoutPipe()
	if err != nil {
		return err
	}

	c.Sessions[i].stderr, err = cmd.StderrPipe()
	if err != nil {
		return err
	}

	c.Sessions[i].stdin, err = cmd.StdinPipe()
	if err != nil {
		return err
	}

	reaped := make(chan struct{})
	c.Sessions[i].reaped = reaped
	start := cmd.Start
	if c.OwnProcessGroup {
		start = func() error { return startOwnGroup(cmd, reaped) }
	}
	var canceler *Canceler
	if c.OwnProcessGroup {
		canceler = c.Canceler
	}
	c.Sessions[i].forgetCancel, err = canceler.start(start, func() { stopProcessGroup(cmd, reaped) })
	if err != nil {
		return err
	}

	c.Sessions[i].running = true
	return nil
}

func (c *LocalhostClient) Wait(i int) error {
	if !c.Sessions[i].running {
		return fmt.Errorf("trying to wait on stopped command")
	}
	err := c.Sessions[i].cmd.Wait()
	c.Sessions[i].running = false
	close(c.Sessions[i].reaped)
	c.Sessions[i].forgetCancel()

	ownGroupCmds.Lock()
	delete(ownGroupCmds.cmds, c.Sessions[i].cmd)
	ownGroupCmds.Unlock()

	return err
}

func (c *LocalhostClient) Close(i int) error {
	return nil
}

func (c *LocalhostClient) Stdin(i int) io.WriteCloser {
	return c.Sessions[i].stdin
}

func (c *LocalhostClient) Write(i int, p []byte) (n int, err error) {
	return c.Sessions[i].stdin.Write(p)
}

func (c *LocalhostClient) WriteClose(i int) error {
	return c.Sessions[i].stdin.Close()
}

func (c *LocalhostClient) Stderr(i int) io.Reader {
	return c.Sessions[i].stderr
}

func (c *LocalhostClient) Stdout(i int) io.Reader {
	return c.Sessions[i].stdout
}

func (c *LocalhostClient) Prefix() (string, string, string, uint16) {
	return c.Name, c.Host, c.User, c.Port
}

func (c *LocalhostClient) Signal(i int, sig os.Signal) error {
	return c.Sessions[i].cmd.Process.Signal(sig)
}

func (c *LocalhostClient) GetName() string {
	return c.Name
}

func (c *LocalhostClient) Connected() bool {
	return true
}

// checkDir returns an error naming dir if it isn't an existing directory.
// Without it, a dir that's a file only fails in the child process, with an
// error that names the shell instead (`fork/exec /bin/bash: not a directory`).
func checkDir(dir string) error {
	if dir == "" {
		return nil
	}

	info, err := os.Stat(dir)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return &fs.PathError{Op: "chdir", Path: dir, Err: err}
	}

	if !info.IsDir() {
		return &fs.PathError{Op: "chdir", Path: dir, Err: errors.New("not a directory")}
	}

	// Also needs search permission, or the error would name the shell
	// (`fork/exec /bin/bash: permission denied`)
	if err := checkDirAccess(dir); err != nil {
		return &fs.PathError{Op: "chdir", Path: dir, Err: err}
	}

	return nil
}

// absFromCwd makes a relative path absolute from sake's working directory.
func absFromCwd(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// isRelativePathArg reports whether a shell argument is an explicitly
// relative path, like `./x` or `../x` (see relativePathPrefixes).
func isRelativePathArg(arg string) bool {
	for _, prefix := range relativePathPrefixes {
		if strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}
