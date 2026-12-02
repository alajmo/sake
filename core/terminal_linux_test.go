package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// inSession prints "own" if the shell is in a session of its own, else
// "shared"
const inSession = `[ "$(ps -o sid= -p $$ | tr -d ' ')" = "$$" ] && echo own || echo shared`

// With NoTerminal, an inventory script runs in a session of its own, without
// sake's terminal
func TestInventoryNoTerminal(t *testing.T) {
	t.Cleanup(func() { NoTerminal = false })
	context := filepath.Join(t.TempDir(), "sake.yaml")

	for noTerminal, want := range map[bool]string{false: "shared", true: "own"} {
		NoTerminal = noTerminal
		hosts, err := EvaluateInventory("bash -c", context, inSession, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(hosts, []string{want}) {
			t.Errorf("with NoTerminal %v the script's session is %v, want %s", noTerminal, hosts, want)
		}
	}
}

// startDetached runs a command without the terminal that starts `sleep 30` in
// the background, and returns its result channel and the pid of sleep
func startDetached(t *testing.T, ctx context.Context) (<-chan error, int) {
	t.Helper()
	NoTerminal = true
	t.Cleanup(func() { NoTerminal = false })
	pidFile := filepath.Join(t.TempDir(), "pid")

	cmd := CommandContext(ctx, "bash", "-c", "sleep 30 & echo $! > "+pidFile+"; wait")
	done := make(chan error, 1)
	go func() {
		_, err := CombinedOutput(cmd)
		done <- err
	}()

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(pidFile)
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
			return done, pid
		}
		if time.Now().After(deadline) {
			t.Fatal("the command didn't start sleep")
		}
	}
}

// gone reports whether the process pid has ended, waiting up to 5 s
func gone(pid int) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return true
		}
		if _, state, _ := strings.Cut(string(stat), ") "); strings.HasPrefix(state, "Z") {
			return true
		}
	}
	return false
}

// Without the terminal, canceling an evaluation's context, or StopCommands,
// kills it with the processes it started
func TestEvaluationStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done, sleep := startDetached(t, ctx)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a canceled evaluation still runs")
	}
	if !gone(sleep) {
		t.Error("a canceled evaluation's sleep still runs")
	}

	done, sleep = startDetached(t, context.Background())
	t.Cleanup(func() {
		detachedCmds.Lock()
		detachedCmds.stopped = false
		detachedCmds.Unlock()
	})
	StopCommands()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("an evaluation still runs after StopCommands")
	}
	if !gone(sleep) {
		t.Error("an evaluation's sleep still runs after StopCommands")
	}

	// sake is quitting, so no more evaluations start
	if out, err := CombinedOutput(CommandContext(context.Background(), "bash", "-c", "echo started")); err == nil {
		t.Errorf("an evaluation starts after StopCommands, and gives %q", out)
	}
}
