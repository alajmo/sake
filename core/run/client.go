package run

import (
	"io"
	"os"
	"sync"
)

type Client interface {
	Connect(SSHDialFunc, bool, string, uint, *sync.Mutex) *ErrConnect
	Run(int, Cmd) error
	Wait(int) error
	Close(int) error
	Stderr(int) io.Reader
	Stdout(int) io.Reader
	Signal(int, os.Signal) error
	GetName() string
	Prefix() (string, string, string, uint16)
	Connected() bool
}

// Cmd is a command for a client to run
type Cmd struct {
	Env     []string
	WorkDir string
	Shell   string
	Cmd     string
	// Become runs the command as another user, with sudo. It's nil for the
	// user the client connected as, and a local client ignores it.
	Become *Become
}

// Become is the user to run a command as
type Become struct {
	User string
	// Password is the password sudo asks for, "" if there's none. It is only
	// written to the standard input of the session, in answer to the prompt of
	// sudo.
	Password string
	// Prompt is the prompt that sudo writes to stderr, so the client knows when
	// to answer. The client sets it for each command.
	Prompt string
	// Empty is set when a password was given, but it's empty
	Empty bool
	// CantAsk is set when the password was to be asked for, but the client
	// can't (the TUI), so the failure says that instead of what to set.
	CantAsk bool
}

type ErrConnect struct {
	Name   string
	Host   string
	User   string
	Port   uint16
	Reason string
}

func (e *ErrConnect) Error() string {
	return e.Reason
}

// StartError is returned when a command couldn't be started, e.g. because its
// local_dir doesn't exist or the shell can't be found. The command counts as
// failed with return code 1.
type StartError struct {
	Err error
}

func (e *StartError) Error() string {
	return e.Err.Error()
}

func (e *StartError) Unwrap() error {
	return e.Err
}

// cwdMu guards the working directory of the sake process: ExecTTY changes it
// (write lock) right before replacing the process, and local commands are
// started under a read lock so they never see the tty task's directory.
var cwdMu sync.RWMutex
