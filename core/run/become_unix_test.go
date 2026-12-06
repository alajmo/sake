//go:build !windows

package run

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// startExecServer starts an ssh server that runs each command with sh, with
// dir first in PATH, and records the commands. It lets the tests put a fake
// sudo in dir, to run the client against.
func startExecServer(t *testing.T, dir string) (*ssh.Client, func() []string) {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(hostSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	var mu sync.Mutex
	var commands []string
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_, chans, reqs, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for newCh := range chans {
			ch, chReqs, err := newCh.Accept()
			if err != nil {
				continue
			}
			go func() {
				for req := range chReqs {
					if req.Type != "exec" {
						_ = req.Reply(false, nil)
						continue
					}
					var payload struct{ Command string }
					_ = ssh.Unmarshal(req.Payload, &payload)
					_ = req.Reply(true, nil)

					mu.Lock()
					commands = append(commands, payload.Command)
					mu.Unlock()

					cmd := exec.Command("sh", "-c", payload.Command)
					cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
					cmd.Stdout = ch
					cmd.Stderr = ch.Stderr()
					stdin, _ := cmd.StdinPipe()
					// Not waited for: the client keeps stdin open when no one asks for a password
					go func() { _, _ = io.Copy(stdin, ch); _ = stdin.Close() }()

					status := 0
					if err := cmd.Run(); err != nil {
						var exitErr *exec.ExitError
						if !errors.As(err, &exitErr) {
							t.Errorf("run: %v", err)
						}
						status = 1
						if exitErr != nil {
							status = exitErr.ExitCode()
						}
					}
					_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))
					_ = ch.Close()
				}
			}()
		}
	}()

	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User:            "test",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	return client, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), commands...)
	}
}

// writeFakeSudo writes a sudo that takes the arguments the client gives it,
// asks for the password on stderr with the prompt, if the file `password`
// exists in dir, reads it from stdin and then runs the command like sudo does
func writeFakeSudo(t *testing.T, dir string, password string) {
	t.Helper()
	script := `#!/bin/sh
dir=$(dirname "$0")
prompt=
while [ "$1" != -- ]; do
	if [ "$1" = -p ]; then prompt=$2; shift; fi
	shift
done
shift
if [ -f "$dir/password" ]; then
	printf '%s' "$prompt" >&2
	IFS= read -r got
	if [ "$got" != "$(cat "$dir/password")" ]; then
		echo "sudo: 1 incorrect password attempt" >&2
		exit 1
	fi
fi
exec "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if password != "" {
		if err := os.WriteFile(filepath.Join(dir, "password"), []byte(password), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// runBecome runs cmd on a server and returns its stdout, stderr and error
func runBecome(t *testing.T, client *ssh.Client, cmd Cmd) (string, string, error) {
	t.Helper()
	c := &SSHClient{conn: client, Sessions: make([]SSHSession, 1), connOpened: true}
	if err := c.Run(0, cmd); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr []byte
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); stdout, _ = io.ReadAll(c.Stdout(0)) }()
	go func() { defer wg.Done(); stderr, _ = io.ReadAll(c.Stderr(0)) }()

	done := make(chan error, 1)
	go func() { wg.Wait(); done <- c.Wait(0) }()
	select {
	case err := <-done:
		return string(stdout), string(stderr), err
	case <-time.After(10 * time.Second):
		t.Fatal("the command didn't finish")
		return "", "", nil
	}
}

func TestBecomePasswordIsAnsweredOnPrompt(t *testing.T) {
	const script = `echo out; echo err >&2; cat; echo done`

	t.Run("right password", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeSudo(t, dir, "s3cr3t it's")
		client, commands := startExecServer(t, dir)

		stdout, stderr, err := runBecome(t, client, Cmd{Cmd: script, Become: &Become{User: "root", Password: "s3cr3t it's"}})
		// The command doesn't see the password: its stdin is /dev/null
		if err != nil || stdout != "out\ndone\n" || stderr != "err\n" {
			t.Errorf("got %q, %q, %v", stdout, stderr, err)
		}
		for _, c := range commands() {
			if strings.Contains(c, "s3cr3t") {
				t.Errorf("the password is in the command line: %s", c)
			}
		}
	})

	t.Run("wrong password", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeSudo(t, dir, "right")
		client, _ := startExecServer(t, dir)

		stdout, stderr, err := runBecome(t, client, Cmd{Cmd: script, Become: &Become{User: "root", Password: "wrong"}})
		var exitErr *ssh.ExitError
		if !errors.As(err, &exitErr) || stdout != "" || stderr != "sudo: 1 incorrect password attempt\n" {
			t.Errorf("got %q, %q, %v", stdout, stderr, err)
		}
	})

	t.Run("no password", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeSudo(t, dir, "right")
		client, _ := startExecServer(t, dir)

		stdout, stderr, err := runBecome(t, client, Cmd{Cmd: script, Become: &Become{User: "root"}})
		var exitErr *ssh.ExitError
		if !errors.As(err, &exitErr) || stdout != "" || !strings.HasPrefix(stderr, "sake: sudo needs a password for root, set become_password") {
			t.Errorf("got %q, %q, %v", stdout, stderr, err)
		}
	})

	t.Run("sudo asks for no password", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeSudo(t, dir, "")
		client, _ := startExecServer(t, dir)

		// The password isn't sent, and the command ends though stdin is open
		stdout, stderr, err := runBecome(t, client, Cmd{Cmd: script, Become: &Become{User: "root", Password: "unused"}})
		if err != nil || stdout != "out\ndone\n" || stderr != "err\n" {
			t.Errorf("got %q, %q, %v", stdout, stderr, err)
		}
	})
}

// The table output reads stdout and stderr like the text output does, so the
// password is sent there too
func TestBecomePasswordInTableOutput(t *testing.T) {
	dir := t.TempDir()
	writeFakeSudo(t, dir, "pw")
	client, _ := startExecServer(t, dir)
	c := &SSHClient{conn: client, Sessions: make([]SSHSession, 1), connOpened: true}

	var wg sync.WaitGroup
	done := make(chan struct{})
	var out, outStdout, outStderr string
	var err error
	go func() {
		defer close(done)
		out, outStdout, outStderr, err = runTableCmd(0, TaskContext{
			client: c,
			cmd:    "echo out; echo err >&2",
			become: &Become{User: "root", Password: "pw"},
		}, &wg, io.Discard)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the command didn't finish")
	}
	if err != nil || outStdout != "out\n" || outStderr != "err\n" || !strings.Contains(out, "out\n") || strings.Contains(out, "sake-become") {
		t.Errorf("got %q, %q, %q, %v", out, outStdout, outStderr, err)
	}
}
