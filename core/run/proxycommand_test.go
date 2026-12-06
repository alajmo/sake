package run

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
)

// TestProxyCommandHelper isn't a test: the ProxyCommand of the tests below
// runs it, to forward its input and output to the address it's given
func TestProxyCommandHelper(t *testing.T) {
	if os.Getenv("SAKE_PROXY_HELPER") != "1" {
		t.Skip("only the ProxyCommand of other tests runs this")
	}
	var args []string
	for i, arg := range os.Args {
		if arg == "--" {
			args = os.Args[i+1:]
		}
	}
	conn, err := net.Dial("tcp", net.JoinHostPort(args[0], args[1]))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go func() { _, _ = io.Copy(conn, os.Stdin); _ = conn.Close() }()
	_, _ = io.Copy(os.Stdout, conn)
	// A command that doesn't end when its input does is only ended by being stopped
	if os.Getenv("SAKE_PROXY_LINGER") == "1" {
		select {}
	}
	os.Exit(0)
}

// helperCommand is a ProxyCommand that connects to its host and port
func helperCommand(env string) string {
	return fmt.Sprintf("env SAKE_PROXY_HELPER=1 %s %q -test.run='^TestProxyCommandHelper$' -- %%h %%p", env, os.Args[0])
}

func skipWithoutShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test ProxyCommands are shell commands")
	}
	// The user's shell runs a ProxyCommand, and these are POSIX shell commands
	t.Setenv("SHELL", "/bin/sh")
}

func TestExpandProxyCommand(t *testing.T) {
	server := dao.Server{Host: "10.0.0.1", HostAlias: "myhost", Port: 2222, User: "deploy"}
	got, err := expandProxyCommand("nc -X 5 %h %p # %r@%h %n/%k 100%% [%j] %T", server)
	if want := "nc -X 5 10.0.0.1 2222 # deploy@10.0.0.1 myhost/10.0.0.1 100% [] NONE"; err != nil || got != want {
		t.Errorf("expandProxyCommand = %q, %v, want %q", got, err, want)
	}

	// The tokens of IdentityAgent: the local user, and the hash of the local host, host, port and user
	local, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	got, err = expandProxyCommand("%u %C", server)
	if want := fmt.Sprintf("%s %x", local.Username, sha1.Sum([]byte(host+"10.0.0.1"+"2222"+"deploy"))); err != nil || got != want {
		t.Errorf("expandProxyCommand = %q, %v, want %q", got, err, want)
	}

	// Without the host as written, %n is the host
	if got, err := expandProxyCommand("%n", dao.Server{Host: "10.0.0.1"}); err != nil || got != "10.0.0.1" {
		t.Errorf("expandProxyCommand(%%n) = %q, %v, want 10.0.0.1", got, err)
	}
	for _, command := range []string{"nc %z", "nc %"} {
		if got, err := expandProxyCommand(command, server); err == nil {
			t.Errorf("expandProxyCommand(%q) = %q, want an error", command, got)
		}
	}
}

// A server with a ProxyCommand connects over it, which is told the host and
// port, and each connection's command ends with it
func TestSetClientsProxyCommand(t *testing.T) {
	skipWithoutShell(t)
	identity, pub, _ := writeKey(t, "")
	port := startSSHServer(t, pub)
	pidFile := filepath.Join(t.TempDir(), "pid")
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}

	connect := func(command string) (*Run, []ErrConnect) {
		t.Helper()
		// 0.0.0.0 would only work if the command is given the host, which it isn't
		server := dao.Server{Name: "remote", Host: "127.0.0.1", Port: port, User: "test", IdentityFile: &identity, IdentityAgent: "none", ProxyCommand: command}
		runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}
		unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
		if err != nil {
			t.Fatal(err)
		}
		return runner, unreachable
	}

	runner, unreachable := connect("echo $$ > " + pidFile + "; exec " + helperCommand("SAKE_PROXY_LINGER=1"))
	if _, ok := runner.RemoteClients["remote"]; !ok {
		t.Fatalf("the server isn't reachable over its ProxyCommand: %+v", unreachable)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("the ProxyCommand isn't running while connected: %v", err)
	}

	runner.CleanupClients()
	deadline := time.Now().Add(5 * time.Second)
	for process.Signal(syscall.Signal(0)) == nil {
		if time.Now().After(deadline) {
			t.Fatal("the ProxyCommand keeps running after the connection is closed")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A command that fails is the reason, with what it said
	_, unreachable = connect("echo 'no route to the host' >&2; exit 3")
	if len(unreachable) != 1 || !strings.Contains(unreachable[0].Reason, "no route to the host") || !strings.Contains(unreachable[0].Reason, "status 3") {
		t.Errorf("unreachable servers are %+v, want remote, with the command's error and status", unreachable)
	}
}

// ParseServers gives a server the ProxyCommand of its ssh config section,
// which wins over a ProxyJump, but not over bastions set in sake, and none
// turns off the one of Host *
func TestParseServersProxyCommand(t *testing.T) {
	sshConfig := filepath.Join(t.TempDir(), "config")
	content := `
Host remote
  HostName 10.0.0.1
  ProxyCommand sh -c "aws ssm start-session --target %h --parameters 'portNumber=%p'"
  ProxyJump jump
Host direct
  HostName 10.0.0.2
  ProxyCommand none
Host behind
  HostName 10.0.0.3
Host *
  ProxyCommand nc -X 5 %h %p
`
	if err := os.WriteFile(sshConfig, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	servers := []dao.Server{
		{Name: "remote", Host: "remote", Port: 22, User: "test"},
		{Name: "direct", Host: "direct", Port: 22, User: "test"},
		{Name: "behind", Host: "behind", Port: 22, User: "test"},
		{Name: "sake", Host: "remote", Port: 22, User: "test", Bastions: []dao.Bastion{{Host: "10.0.0.9", User: "test", Port: 22}}},
	}
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"remote": `sh -c "aws ssm start-session --target %h --parameters 'portNumber=%p'"`,
		"direct": "",
		"behind": "nc -X 5 %h %p",
		"sake":   "",
	}
	for _, server := range servers {
		if server.ProxyCommand != want[server.Name] {
			t.Errorf("%s has ProxyCommand %q, want %q", server.Name, server.ProxyCommand, want[server.Name])
		}
	}
	if len(servers[0].Bastions) != 0 {
		t.Errorf("remote has bastions %+v, want none: the ProxyCommand wins over the ProxyJump", servers[0].Bastions)
	}
	if len(servers[3].Bastions) != 1 {
		t.Errorf("the server with a bastion in sake has bastions %+v, want it", servers[3].Bastions)
	}
}

// The host key is checked over a ProxyCommand as over TCP: a key in the known
// hosts file is trusted, and an unknown host isn't, without asking
func TestProxyCommandChecksHostKey(t *testing.T) {
	skipWithoutShell(t)
	identity, pub, _ := writeKey(t, "")
	port := startSSHServer(t, pub)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))

	// The server's host key, which the handshake gives before it logs in
	var hostKey ssh.PublicKey
	_, _ = ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User: "test",
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			hostKey = key
			return errors.New("only the key is wanted")
		},
	})
	if hostKey == nil {
		t.Fatal("the test server gave no host key")
	}
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, []byte(knownhosts.Line([]string{addr}, hostKey)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "empty_known_hosts")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	connect := func(knownHostsFile string) (*Run, []ErrConnect) {
		t.Helper()
		server := dao.Server{Name: "remote", Host: "127.0.0.1", Port: port, User: "test", IdentityFile: &identity, IdentityAgent: "none", ProxyCommand: helperCommand("")}
		runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, KnownHostsFile: knownHostsFile}, NoPrompt: true, Canceler: NewCanceler()}
		unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(runner.CleanupClients)
		return runner, unreachable
	}

	runner, unreachable := connect(knownHosts)
	if _, ok := runner.RemoteClients["remote"]; !ok {
		t.Errorf("the host in the known hosts file isn't reachable: %+v", unreachable)
	}
	_, unreachable = connect(empty)
	if len(unreachable) != 1 || !strings.Contains(unreachable[0].Reason, "unknown host") {
		t.Errorf("unreachable servers are %+v, want remote, with an unknown host", unreachable)
	}
}

// A ProxyCommand that never connects is unreachable after default_timeout,
// and its process ends
func TestProxyCommandTimesOut(t *testing.T) {
	skipWithoutShell(t)
	identity, _, _ := writeKey(t, "")
	pidFile := filepath.Join(t.TempDir(), "pid")
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	server := dao.Server{Name: "remote", Host: "127.0.0.1", Port: 22, User: "test", IdentityFile: &identity, IdentityAgent: "none", ProxyCommand: "echo $$ > " + pidFile + "; exec sleep 60"}
	runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 1, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}

	start := time.Now()
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)
	if len(unreachable) != 1 || time.Since(start) > 4*time.Second {
		t.Errorf("unreachable servers are %+v after %v, want remote, after about 1s", unreachable, time.Since(start))
	}

	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	process, _ := os.FindProcess(pid)
	deadline := time.Now().Add(5 * time.Second)
	for process.Signal(syscall.Signal(0)) == nil {
		if time.Now().After(deadline) {
			t.Fatal("the ProxyCommand keeps running after the timeout")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A command that was stopped, and exits with a status for it, isn't blamed
// for a connection that failed for another reason: here an unknown host key
func TestProxyCommandStoppedIsntBlamed(t *testing.T) {
	skipWithoutShell(t)
	identity, pub, _ := writeKey(t, "")
	port := startSSHServer(t, pub)
	empty := filepath.Join(t.TempDir(), "empty_known_hosts")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	// A shell that exits with status 143 when it's stopped, like a wrapper does
	command := "trap 'exit 143' TERM; " + helperCommand("SAKE_PROXY_LINGER=1")
	server := dao.Server{Name: "remote", Host: "127.0.0.1", Port: port, User: "test", IdentityFile: &identity, IdentityAgent: "none", ProxyCommand: command}
	runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, KnownHostsFile: empty}, NoPrompt: true, Canceler: NewCanceler()}
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)
	if len(unreachable) != 1 || !strings.Contains(unreachable[0].Reason, "unknown host") || strings.Contains(unreachable[0].Reason, "status") {
		t.Errorf("unreachable servers are %+v, want remote, with the unknown host and no exit status", unreachable)
	}
}

// A command that ended before sake wrote to it is why the connection failed,
// with its exit status, also when the write fails with a broken pipe before
// anything is read
func TestProxyCommandExitStatusAfterBrokenPipe(t *testing.T) {
	skipWithoutShell(t)
	conn, err := startProxyCommand("echo gone >&2; exit 3", "host:22")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	<-conn.reaped
	if _, err := conn.Write([]byte("SSH-2.0-test\r\n")); err == nil {
		t.Fatal("writing to a command that ended succeeded")
	}
	got := conn.explain(errors.New("ssh: handshake failed")).Error()
	if !strings.Contains(got, "status 3") || !strings.Contains(got, "gone") {
		t.Errorf("explain = %q, want the exit status 3 and what it wrote", got)
	}
}
