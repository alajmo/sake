package core

import (
	"bytes"
	"context"
	"os/exec"
	"sync"
)

// NoTerminal keeps the commands sake runs to evaluate values (env and password
// values written as $(...), inventory scripts) off sake's terminal, so that one
// that would ask on it fails instead. The TUI sets it, as it owns the terminal.
// See CommandContext.
var NoTerminal bool

// detachedCmds are the running commands CombinedOutput started without the
// terminal, which StopCommands stops
var detachedCmds = struct {
	sync.Mutex
	cmds map[*exec.Cmd]bool
}{cmds: make(map[*exec.Cmd]bool)}

// CommandContext returns exec.CommandContext(ctx, name, args...), for a
// command that evaluates a value, to run with CombinedOutput. With NoTerminal
// it runs without sake's terminal, in its own process group, and canceling
// ctx kills the group, so also the processes it started.
func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	if NoTerminal {
		detach(cmd)
	}
	return cmd
}

// Command is CommandContext with a context that's never canceled
func Command(name string, args ...string) *exec.Cmd {
	return CommandContext(context.Background(), name, args...)
}

// CombinedOutput runs cmd, made with CommandContext, and returns its combined
// stdout and stderr, as cmd.CombinedOutput does. Without the terminal, it's
// one of the commands StopCommands stops.
func CombinedOutput(cmd *exec.Cmd) ([]byte, error) {
	if !NoTerminal {
		return cmd.CombinedOutput()
	}

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	detachedCmds.Lock()
	detachedCmds.cmds[cmd] = true
	detachedCmds.Unlock()

	err := cmd.Wait()

	detachedCmds.Lock()
	delete(detachedCmds.cmds, cmd)
	detachedCmds.Unlock()

	return out.Bytes(), err
}

// StopCommands kills the running commands CombinedOutput started without the
// terminal, with the processes they started, for when sake quits
func StopCommands() {
	detachedCmds.Lock()
	defer detachedCmds.Unlock()
	for cmd := range detachedCmds.cmds {
		killGroup(cmd)
	}
}
