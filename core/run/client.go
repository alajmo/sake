package run

import (
	"io"
	"os"
	"sync"
)

type Client interface {
	Connect(SSHDialFunc, bool, string, uint, *sync.Mutex) *ErrConnect
	Run(int, []string, string, string, string) error
	Wait(int) error
	Close(int) error
	Write(int, []byte) (n int, err error)
	WriteClose(int) error
	Stdin(int) io.WriteCloser
	Stderr(int) io.Reader
	Stdout(int) io.Reader
	Signal(int, os.Signal) error
	GetName() string
	Prefix() (string, string, string, uint16)
	Connected() bool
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
