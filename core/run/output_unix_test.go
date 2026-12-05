//go:build !windows

package run

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

// runLocal runs cmd on a new local client with runTextCmd, or runTableCmd
// with table, and returns what register would get and what was printed
func runLocal(t *testing.T, cmd string, print string, register string, table bool) (out string, stdout string, stderr string) {
	t.Helper()
	ctx := TaskContext{
		client: &LocalhostClient{Sessions: []LocalSession{{}}},
		print:  print,
		shell:  "sh -c",
		cmd:    cmd,
	}

	var printedOut, printedErr bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		if table {
			out, _, _, _ = runTableCmd(0, ctx, &wg, &printedErr)
		} else {
			out, _, _, _ = runTextCmd(0, ctx, "", register, &wg, &printedOut, &printedErr)
		}
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%q with print %q doesn't finish", cmd, print)
	}
	return out, printedOut.String(), printedErr.String()
}

// A stream that isn't printed is still read, so a command writing a lot to
// it doesn't block
func TestTextOutputReadsTheStreamNotPrinted(t *testing.T) {
	big := "head -c 200000 /dev/zero | tr '\\0' a"

	_, _, stderr := runLocal(t, big+"; echo done >&2", "stderr", "", false)
	if stderr != "done\n" {
		t.Errorf("print stderr printed %q to stderr, want %q", stderr, "done\n")
	}

	_, stdout, _ := runLocal(t, big+" >&2; echo done", "stdout", "", false)
	if stdout != "done\n" {
		t.Errorf("print stdout printed %q to stdout, want %q", stdout, "done\n")
	}
}

// The stream that isn't printed is registered once
func TestTextOutputRegistersOnce(t *testing.T) {
	out, _, _ := runLocal(t, "echo hello", "stderr", "out", false)
	if out != "hello\n" {
		t.Errorf("print stderr registered %q, want %q", out, "hello\n")
	}

	out, _, _ = runLocal(t, "echo hello >&2", "stdout", "out", false)
	if out != "hello\n" {
		t.Errorf("print stdout registered %q, want %q", out, "hello\n")
	}
}

// Output from stdout and stderr is collected whole, from both streams at once
// (run with -race to see the writes race)
func TestOutputCollectsBothStreams(t *testing.T) {
	cmd := "i=0; while [ $i -lt 200 ]; do echo o; echo e >&2; i=$((i+1)); done"
	for _, table := range []bool{false, true} {
		out, _, _ := runLocal(t, cmd, "", "out", table)
		if n := strings.Count(out, "o\n"); n != 200 {
			t.Errorf("table %v collected %d lines from stdout, want 200", table, n)
		}
		if n := strings.Count(out, "e\n"); n != 200 {
			t.Errorf("table %v collected %d lines from stderr, want 200", table, n)
		}
	}
}
