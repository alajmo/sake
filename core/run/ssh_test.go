package run

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha1"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
)

// writeKey writes a new private key, encrypted if passphrase isn't empty, and
// returns its path, public key and private key
func writeKey(t *testing.T, passphrase string) (string, ssh.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return path, sshPub, priv
}

// startAgent serves an ssh-agent with keys, at SSH_AUTH_SOCK, and returns the
// number of connections open to it
func startAgent(t *testing.T, keys ...ed25519.PrivateKey) func() int64 {
	t.Helper()
	var open atomic.Int64
	keyring := agent.NewKeyring()
	for _, key := range keys {
		if err := keyring.Add(agent.AddedKey{PrivateKey: key}); err != nil {
			t.Fatal(err)
		}
	}

	// Unix socket paths are short (104 bytes on macOS), which t.TempDir()'s
	// path can be longer than
	dir, err := os.MkdirTemp("", "sake")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "agent.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			open.Add(1)
			go func() {
				_ = agent.ServeAgent(keyring, conn)
				_ = conn.Close()
				open.Add(-1)
			}()
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)
	return open.Load
}

// startSSHServer serves SSH on localhost, accepting only the key authorized,
// and returns its port. It forwards connections (direct-tcpip), as a bastion
// does, and has no sessions.
func startSSHServer(t *testing.T, authorized ssh.PublicKey) uint16 {
	t.Helper()
	port, _ := startCountingSSHServer(t, authorized)
	return port
}

// startCountingSSHServer is startSSHServer that also returns the number of SSH
// connections open on it
func startCountingSSHServer(t *testing.T, authorized ssh.PublicKey) (uint16, func() int64) {
	t.Helper()
	var open atomic.Int64
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), authorized.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("unknown key")
		},
	}
	config.AddHostKey(hostSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				sconn, chans, reqs, err := ssh.NewServerConn(conn, config)
				if err != nil {
					_ = conn.Close()
					return
				}
				open.Add(1)
				go func() { _ = sconn.Wait(); open.Add(-1) }()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "direct-tcpip" {
						_ = ch.Reject(ssh.Prohibited, "no sessions")
						continue
					}
					go forward(ch)
				}
			}()
		}
	}()
	return uint16(listener.Addr().(*net.TCPAddr).Port), open.Load
}

// forward connects a direct-tcpip channel to the address it asks for
func forward(newCh ssh.NewChannel) {
	var to struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(newCh.ExtraData(), &to); err != nil {
		_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	target, err := net.Dial("tcp", net.JoinHostPort(to.Host, strconv.Itoa(int(to.Port))))
	if err != nil {
		_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := newCh.Accept()
	if err != nil {
		_ = target.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() { _, _ = io.Copy(ch, target); _ = ch.Close() }()
	go func() { _, _ = io.Copy(target, ch); _ = target.Close() }()
}

// startSilentServer accepts TCP connections on localhost and never answers,
// like a host whose SSH server hangs, and returns its port
func startSilentServer(t *testing.T) uint16 {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	return uint16(listener.Addr().(*net.TCPAddr).Port)
}

// Without a prompt, a known host passes, and an unknown host fails without
// being added to the known hosts
func TestVerifyHostNoPrompt(t *testing.T) {
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, knownKey, _ := writeKey(t, "")
	_, unknownKey, _ := writeKey(t, "")
	if err := AddKnownHost("192.0.2.1:22", knownKey, knownHosts); err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 22}
	var mu sync.Mutex

	if err := VerifyHost(knownHosts, &mu, true, "192.0.2.1:22", remote, knownKey); err != nil {
		t.Errorf("known host fails: %v", err)
	}

	before, err := os.ReadFile(knownHosts)
	if err != nil {
		t.Fatal(err)
	}
	err = VerifyHost(knownHosts, &mu, true, "192.0.2.2:22", remote, unknownKey)
	if err == nil || !strings.Contains(err.Error(), "unknown host") {
		t.Errorf("unknown host gives %v, want an unknown host error", err)
	}
	after, err := os.ReadFile(knownHosts)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("unknown host is added to the known hosts:\n%s", after)
	}
	if !mu.TryLock() {
		t.Error("the mutex is left locked")
	}
}

// Without a prompt, a server whose identity file needs a passphrase is
// unreachable, and a local server with the same file still gets a client
func TestSetClientsNoPromptPassphrase(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	if err := os.Unsetenv("SSH_AUTH_SOCK"); err != nil {
		t.Fatal(err)
	}
	identity, _, _ := writeKey(t, "secret")

	servers := []dao.Server{
		{Name: "local", Host: "localhost", Local: true, IdentityFile: &identity},
		// Nothing listens on port 1, if sake connects
		{Name: "remote", Host: "127.0.0.1", Port: 1, IdentityFile: &identity},
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 1}, NoPrompt: true}

	numClients := len(servers) * 2
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
	if err != nil {
		t.Fatal(err)
	}
	if len(unreachable) != 1 || unreachable[0].Name != "remote" || !strings.Contains(unreachable[0].Reason, "needs a passphrase") {
		t.Errorf("unreachable servers are %+v, want remote, which needs a passphrase", unreachable)
	}
	if _, ok := runner.LocalClients["local"]; !ok {
		t.Error("local server has no client")
	}
}

// Without a prompt, a server whose identity file needs a passphrase connects
// with the ssh-agent's keys, as the key may be there without its .pub file.
// If they don't work, the reason also names the key.
func TestSetClientsNoPromptPassphraseWithAgent(t *testing.T) {
	inAgent, inAgentPub, inAgentPriv := writeKey(t, "secret")
	notInAgent, notInAgentPub, _ := writeKey(t, "secret")
	startAgent(t, inAgentPriv)

	servers := []dao.Server{
		{Name: "in-agent", Host: "127.0.0.1", Port: startSSHServer(t, inAgentPub), User: "test", IdentityFile: &inAgent},
		{Name: "not-in-agent", Host: "127.0.0.1", Port: startSSHServer(t, notInAgentPub), User: "test", IdentityFile: &notInAgent},
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true}

	numClients := len(servers) * 2
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)

	if _, ok := runner.RemoteClients["in-agent"]; !ok {
		t.Errorf("in-agent doesn't connect with the agent's key, unreachable servers are %+v", unreachable)
	}
	if len(unreachable) != 1 || unreachable[0].Name != "not-in-agent" ||
		!strings.Contains(unreachable[0].Reason, "unable to authenticate") || !strings.Contains(unreachable[0].Reason, "needs a passphrase") {
		t.Errorf("unreachable servers are %+v, want not-in-agent, which can't authenticate and needs a passphrase", unreachable)
	}
}

// Canceling a run closes its SSH connections
func TestCancelerClosesConnections(t *testing.T) {
	identity, pub, priv := writeKey(t, "secret")
	startAgent(t, priv)
	servers := []dao.Server{{Name: "remote", Host: "127.0.0.1", Port: startSSHServer(t, pub), User: "test", IdentityFile: &identity}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	canceler := NewCanceler()
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: canceler}

	numClients := len(servers) * 2
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
	if err != nil || len(unreachable) > 0 {
		t.Fatalf("connecting gives %v, %+v", err, unreachable)
	}
	t.Cleanup(runner.CleanupClients)

	canceler.Cancel()

	closed := make(chan error, 1)
	go func() { closed <- runner.RemoteClients["remote"].(*SSHClient).conn.Wait() }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection is still open after Cancel")
	}
}

// Canceling a run aborts the SSH connections it's making
func TestCancelerAbortsConnecting(t *testing.T) {
	// A server that accepts connections and never answers
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()

	password := "unused"
	servers := []dao.Server{{Name: "silent", Host: "127.0.0.1", Port: uint16(listener.Addr().(*net.TCPAddr).Port), User: "test", Password: &password}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	canceler := NewCanceler()
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 20, DisableVerifyHost: true}, NoPrompt: true, Canceler: canceler}

	time.AfterFunc(200*time.Millisecond, canceler.Cancel)
	done := make(chan error, 1)
	go func() {
		numClients := len(servers) * 2
		_, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("connecting goes on after Cancel")
	}
}

// Canceling a run aborts a connection being made through a bastion
func TestCancelerAbortsConnectingThroughBastion(t *testing.T) {
	identity, pub, priv := writeKey(t, "secret")
	startAgent(t, priv)
	bastion := dao.Bastion{Host: "127.0.0.1", Port: startSSHServer(t, pub), User: "test"}
	servers := []dao.Server{{
		Name: "behind", Host: "127.0.0.1", Port: startSilentServer(t), User: "test",
		IdentityFile: &identity, Bastions: []dao.Bastion{bastion},
	}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	canceler := NewCanceler()
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 20, DisableVerifyHost: true}, NoPrompt: true, Canceler: canceler}

	time.AfterFunc(300*time.Millisecond, canceler.Cancel)
	done := make(chan error, 1)
	go func() {
		numClients := len(servers) * 2
		_, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("connecting through the bastion goes on after Cancel")
	}
}

// Cancel returns at once, also when a stop blocks
func TestCancelDoesntWaitForStops(t *testing.T) {
	canceler := NewCanceler()
	blocked := make(chan struct{})
	t.Cleanup(func() { close(blocked) })
	if _, err := canceler.start(func() error { return nil }, func() { <-blocked }); err != nil {
		t.Fatal(err)
	}

	done := make(chan bool)
	go func() {
		canceler.Cancel()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Cancel waits for a stop that blocks")
	}
}

// When reading the answer fails (stdin is closed), the prompt is unlocked
// for the next unknown host instead of blocking it forever
func TestAskIsHostTrustedUnlocksOnReadError(t *testing.T) {
	_, key, _ := writeKey(t, "")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	stdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = stdin; _ = r.Close() })

	var mu sync.Mutex
	if askIsHostTrusted("a", key, &mu) {
		t.Fatal("trusted a host without an answer")
	}
	if !mu.TryLock() {
		t.Fatal("the prompt stays locked after a failed read")
	}
	mu.Unlock()
}

// connectRefusingServer connects to an in-process SSH server that opens
// sessions but refuses to run commands in them, and returns the client and
// the number of sessions open on the server
func connectRefusingServer(t *testing.T) (*ssh.Client, func() int64) {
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

	var open atomic.Int64
	// Both ends send their version first, so they can't use net.Pipe
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		serverConn, err := listener.Accept()
		if err != nil {
			return
		}
		t.Cleanup(func() { _ = serverConn.Close() })
		_, chans, reqs, err := ssh.NewServerConn(serverConn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for newCh := range chans {
			ch, chReqs, err := newCh.Accept()
			if err != nil {
				continue
			}
			open.Add(1)
			go func() {
				// Refuse exec; the requests end once the client closes the channel
				for req := range chReqs {
					_ = req.Reply(false, nil)
				}
				_ = ch.Close()
				open.Add(-1)
			}()
		}
	}()

	clientConn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn, chans, reqs, err := ssh.NewClientConn(clientConn, "test", &ssh.ClientConfig{
		User:            "test",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	client := ssh.NewClient(conn, chans, reqs)
	t.Cleanup(func() { _ = client.Close() })
	return client, open.Load
}

// A command that fails to start closes its session
func TestRunClosesSessionThatFailsToStart(t *testing.T) {
	conn, openSessions := connectRefusingServer(t)
	client := &SSHClient{conn: conn, Sessions: make([]SSHSession, 3)}

	for i := range client.Sessions {
		if err := client.Run(i, Cmd{Shell: "", Cmd: "true"}); err == nil {
			t.Fatal("a refused command started")
		}
	}

	for deadline := time.Now().Add(5 * time.Second); openSessions() > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions are still open", openSessions())
		}
	}
}

// A local server doesn't connect over SSH, so sake run doesn't load its key
// or password: no passphrase prompt, and no $(...) evaluation of it
func TestSetClientsSkipsLocalServerAuth(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "evaluated")
	password := "$(touch " + marker + ")"
	servers := []dao.Server{{Name: "local", Host: "localhost", Local: true, Password: &password}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 1}}

	numClients := len(servers) * 2
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
	if err != nil || len(unreachable) > 0 {
		t.Fatalf("connecting gives %v, %+v", err, unreachable)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the local server's password was evaluated")
	}
	if _, ok := runner.LocalClients["local"]; !ok {
		t.Error("local server has no client")
	}
}

// waitForConnections waits until open() is want, and fails if it isn't
// within a few seconds
func waitForConnections(t *testing.T, open func() int64, want int64, what string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); open() != want; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d connections are open on the bastion, want %d", what, open(), want)
		}
	}
}

// The connections to a bastion are closed with the server's connection, and
// when connecting to the server through it fails
func TestBastionConnectionsAreClosed(t *testing.T) {
	identity, pub, priv := writeKey(t, "secret")
	startAgent(t, priv)
	bastionPort, open := startCountingSSHServer(t, pub)
	bastion := dao.Bastion{Host: "127.0.0.1", Port: bastionPort, User: "test"}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}

	connect := func(server dao.Server) (*Run, []ErrConnect) {
		t.Helper()
		runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}
		unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
		if err != nil {
			t.Fatal(err)
		}
		return runner, unreachable
	}

	// Server reachable through the bastion (another test SSH server)
	server := dao.Server{
		Name: "behind", Host: "127.0.0.1", Port: startSSHServer(t, pub), User: "test",
		IdentityFile: &identity, Bastions: []dao.Bastion{bastion},
	}
	runner, unreachable := connect(server)
	if len(unreachable) > 0 {
		t.Fatalf("unreachable servers are %+v", unreachable)
	}
	waitForConnections(t, open, 1, "connected")
	runner.CleanupClients()
	waitForConnections(t, open, 0, "after CleanupClients")

	// Nothing listens on port 1 behind the bastion
	server.Port = 1
	_, unreachable = connect(server)
	if len(unreachable) != 1 {
		t.Fatalf("unreachable servers are %+v, want behind", unreachable)
	}
	waitForConnections(t, open, 0, "after failing to connect through it")
}

// A server whose bastion fails is listed under its own name, with the
// bastion in the reason
func TestFailingBastionNamesTheServer(t *testing.T) {
	identity, _, priv := writeKey(t, "secret")
	startAgent(t, priv)
	server := dao.Server{
		Name: "behind", Host: "10.0.0.9", Port: 2222, User: "deploy", IdentityFile: &identity,
		Bastions: []dao.Bastion{{Host: "127.0.0.1", Port: 1, User: "test"}},
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}

	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
	if err != nil {
		t.Fatal(err)
	}
	if len(unreachable) != 1 {
		t.Fatalf("unreachable servers are %+v, want behind", unreachable)
	}
	u := unreachable[0]
	if u.Name != "behind" || u.Host != "10.0.0.9" || u.User != "deploy" || u.Port != 2222 || !strings.HasPrefix(u.Reason, "bastion 127.0.0.1:1: ") {
		t.Errorf("unreachable server is %+v, want behind (deploy@10.0.0.9:2222) with the bastion 127.0.0.1:1 in the reason", u)
	}
}

// SetClients closes its connection to the ssh-agent once it's connected
func TestSetClientsClosesAgentConnection(t *testing.T) {
	identity, pub, priv := writeKey(t, "secret")
	agentConns := startAgent(t, priv)
	servers := []dao.Server{{Name: "remote", Host: "127.0.0.1", Port: startSSHServer(t, pub), User: "test", IdentityFile: &identity}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}

	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
	if err != nil || len(unreachable) > 0 {
		t.Fatalf("connecting gives %v, %+v", err, unreachable)
	}
	t.Cleanup(runner.CleanupClients)

	for deadline := time.Now().Add(5 * time.Second); agentConns() > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections to the agent are still open", agentConns())
		}
	}
}

// A server that accepts the connection and never answers is unreachable once
// default_timeout passes, also through a bastion, instead of hanging the run
func TestHandshakeTimesOut(t *testing.T) {
	identity, pub, priv := writeKey(t, "secret")
	startAgent(t, priv)
	silent := startSilentServer(t)
	bastion := dao.Bastion{Host: "127.0.0.1", Port: startSSHServer(t, pub), User: "test"}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}

	tests := []struct {
		name     string
		bastions []dao.Bastion
		canceler *Canceler
	}{
		{"direct", nil, nil},
		{"direct, cancelable", nil, NewCanceler()},
		{"through a bastion", []dao.Bastion{bastion}, NewCanceler()},
	}
	for _, tt := range tests {
		server := dao.Server{Name: "silent", Host: "127.0.0.1", Port: silent, User: "test", IdentityFile: &identity, Bastions: tt.bastions}
		runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 1, DisableVerifyHost: true}, NoPrompt: true, Canceler: tt.canceler}

		done := make(chan []ErrConnect, 1)
		go func() {
			unreachable, _ := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
			done <- unreachable
		}()
		select {
		case unreachable := <-done:
			if len(unreachable) != 1 || !strings.Contains(unreachable[0].Reason, "timed out") {
				t.Errorf("%s: unreachable servers are %+v, want silent, timed out", tt.name, unreachable)
			}
			runner.CleanupClients()
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: connecting to a server that never answers doesn't time out", tt.name)
		}
	}
}

// Checking the host key, which can ask the user, doesn't count toward the
// handshake's timeout
func TestHandshakeTimeoutSkipsHostKeyCheck(t *testing.T) {
	_, pub, priv := writeKey(t, "")
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	port := startSSHServer(t, pub)
	config := &ssh.ClientConfig{
		User:    "test",
		Auth:    []ssh.AuthMethod{ssh.PublicKeys(signer)},
		Timeout: 300 * time.Millisecond,
		HostKeyCallback: func(string, net.Addr, ssh.PublicKey) error {
			time.Sleep(time.Second) // the user thinks it over
			return nil
		},
	}
	client, err := dialSSH("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), config)
	if err != nil {
		t.Fatalf("connecting with a slow host key check gives %v", err)
	}
	_ = client.Close()
}

// The handshake's timeout ends with the handshake: a connection that is set up
// isn't closed when the timeout passes, also when it re-keys after, which
// x/crypto only checks the host key for again if it changed.
func TestHandshakeTimeoutAllowsRekeys(t *testing.T) {
	_, pub, priv := writeKey(t, "")
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	port := startSSHServer(t, pub)
	config := &ssh.ClientConfig{
		Config:          ssh.Config{RekeyThreshold: 256},
		User:            "test",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		Timeout:         300 * time.Millisecond,
		HostKeyCallback: func(string, net.Addr, ssh.PublicKey) error { return nil },
	}
	client, err := dialSSH("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	// Past the timeout, the connection is still there
	time.Sleep(2 * config.Timeout)

	// Each request is more than the threshold, so the connection re-keys
	payload := bytes.Repeat([]byte("x"), 512)
	for i := range 20 {
		if _, _, err := client.SendRequest("test@sake", true, payload); err != nil {
			t.Fatalf("request %d, after the handshake's timeout, failed: %v", i, err)
		}
	}
}

// slowFirstRead delays the first read of a connection
type slowFirstRead struct {
	net.Conn
	delay time.Duration
	once  sync.Once
}

func (c *slowFirstRead) Read(p []byte) (int, error) {
	c.once.Do(func() { time.Sleep(c.delay) })
	return c.Conn.Read(p)
}

// Pausing the timeout for the host key check keeps the time spent before
// it, so the handshake times out when the time before and after it adds up
func TestHandshakeTimeoutKeepsTimeSpent(t *testing.T) {
	_, pub, priv := writeKey(t, "")
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(startSSHServer(t, pub))))
	connect := func(after time.Duration) error {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		config := &ssh.ClientConfig{
			User:            "test",
			Timeout:         time.Second,
			HostKeyCallback: func(string, net.Addr, ssh.PublicKey) error { return nil },
			Auth: []ssh.AuthMethod{ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
				time.Sleep(after)
				return []ssh.Signer{signer}, nil
			})},
		}
		client, err := newClientConn(&slowFirstRead{Conn: conn, delay: 600 * time.Millisecond}, addr, config, func() { _ = conn.Close() })
		if err == nil {
			_ = client.Close()
		}
		return err
	}

	if err := connect(0); err != nil {
		t.Fatalf("a handshake within the timeout fails: %v", err)
	}
	if err := connect(600 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("a handshake taking 1.2s of a 1s timeout gives %v, want a timeout", err)
	}
}

// blockingClose is a connection through a stalled bastion: its Close blocks
// until the TCP connection under it is closed
type blockingClose struct {
	net.Conn
	transportClosed chan struct{}
}

func (c *blockingClose) Close() error {
	<-c.transportClosed
	return c.Conn.Close()
}

// A handshake that times out is ended by closing the TCP connection under
// it, as closing the connection itself can block
func TestHandshakeTimeoutAbortsWithoutClosing(t *testing.T) {
	tcp, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(startSilentServer(t)))))
	if err != nil {
		t.Fatal(err)
	}
	conn := &blockingClose{Conn: tcp, transportClosed: make(chan struct{})}
	var once sync.Once
	closeTransport := func() { once.Do(func() { close(conn.transportClosed) }); _ = tcp.Close() }
	t.Cleanup(closeTransport)

	config := &ssh.ClientConfig{
		User:            "test",
		Timeout:         300 * time.Millisecond,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}
	done := make(chan error, 1)
	go func() {
		_, err := newClientConn(conn, "silent", config, closeTransport)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Errorf("the handshake gives %v, want a timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a timed out handshake waits for a close that blocks")
	}
}

// IdentityAgent values are read as ssh reads them
func TestAgentSocket(t *testing.T) {
	t.Setenv("HOME", "/home/test")
	t.Setenv("SSH_AUTH_SOCK", "/run/agent.sock")
	t.Setenv("OTHER_SOCK", "/run/other.sock")
	server := dao.Server{Host: "db.lab", User: "deploy", Port: 2222}

	tests := []struct {
		identityAgent string
		want          string
	}{
		{"", "/run/agent.sock"},
		{"SSH_AUTH_SOCK", "/run/agent.sock"},
		{"none", ""},
		{"$OTHER_SOCK", "/run/other.sock"},
		{"${OTHER_SOCK}", "/run/other.sock"},
		{"/run/1password.sock", "/run/1password.sock"},
		{"~/Library/Group Containers/1password/agent.sock", "/home/test/Library/Group Containers/1password/agent.sock"},
		{"${HOME}/.1password/agent.sock", "/home/test/.1password/agent.sock"},
		{"%d/.1password/agent.sock", "/home/test/.1password/agent.sock"},
		{"/run/%r@%h:%p.sock", "/run/deploy@db.lab:2222.sock"},
		{"/run/100%%.sock", "/run/100%.sock"},
		// As in ssh, an unset $VAR means no agent
		{"$UNSET_SOCK", ""},
	}
	for _, tt := range tests {
		server.IdentityAgent = tt.identityAgent
		got, err := agentSocket(server)
		if err != nil {
			t.Errorf("agentSocket(%q) returned %v", tt.identityAgent, err)
		} else if got != tt.want {
			t.Errorf("agentSocket(%q) = %q, want %q", tt.identityAgent, got, tt.want)
		}
	}

	// %C is the hash of the local host name, the host, the port and the user
	local, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	server.IdentityAgent = "/run/%C.sock"
	want := fmt.Sprintf("/run/%x.sock", sha1.Sum([]byte(local+"db.lab2222deploy")))
	if got, err := agentSocket(server); err != nil || got != want {
		t.Errorf("agentSocket(%%C) = %q, %v, want %q", got, err, want)
	}

	// As in ssh, an invalid variable name, an unset ${VAR} or an unknown token
	// is an error, instead of a path that was never written
	for _, identityAgent := range []string{"$HOME/agent.sock", "${UNSET_DIR}/agent.sock", "%n/agent.sock", "/run/agent%"} {
		server.IdentityAgent = identityAgent
		if got, err := agentSocket(server); err == nil {
			t.Errorf("agentSocket(%q) = %q, want an error", identityAgent, got)
		}
	}
}

// A server connects with the agent its IdentityAgent names, as in #64, where
// SSH_AUTH_SOCK had a literal ~ and only the ssh config had the 1Password
// agent. A server with IdentityAgent none uses no agent.
func TestSetClientsUsesIdentityAgent(t *testing.T) {
	_, pub, priv := writeKey(t, "")
	agentConns := startAgent(t, priv)
	sock := os.Getenv("SSH_AUTH_SOCK")
	t.Setenv("HOME", filepath.Dir(sock))
	t.Setenv("SSH_AUTH_SOCK", "~/Library/Group Containers/1password/agent.sock")

	port := startSSHServer(t, pub)
	servers := []dao.Server{
		{Name: "agent", Host: "127.0.0.1", Port: port, User: "test", IdentityAgent: "~/agent.sock"},
		{Name: "no-agent", Host: "127.0.0.1", Port: port, User: "test", IdentityAgent: "none"},
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true}

	numClients := len(servers) * 2
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)

	if _, ok := runner.RemoteClients["agent"]; !ok {
		t.Errorf("the server doesn't connect with its IdentityAgent, unreachable servers are %+v", unreachable)
	}
	if len(unreachable) != 1 || unreachable[0].Name != "no-agent" {
		t.Errorf("unreachable servers are %+v, want no-agent, which has no key", unreachable)
	}
	waitForConnections(t, agentConns, 0, "agent")
}

// A run with only local servers doesn't open the agent, so a broken
// SSH_AUTH_SOCK doesn't fail it
func TestSetClientsLocalOnlySkipsAgent(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "~/missing/agent.sock")
	servers := []dao.Server{{Name: "local", Host: "localhost", Local: true}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5}}

	if _, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2)); err != nil {
		t.Errorf("a local run fails on the agent: %v", err)
	}
}

// ParseServers gives a server the IdentityAgent of its host as written, also
// from Host *, before HostName replaces the host
func TestParseServersSetsIdentityAgent(t *testing.T) {
	sshConfig := filepath.Join(t.TempDir(), "config")
	content := "Host alias\n  HostName 10.0.0.1\n\nHost *\n  IdentityAgent \"~/Group Containers/agent.sock\"\n"
	if err := os.WriteFile(sshConfig, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	servers := []dao.Server{
		{Name: "unlisted", Host: "test.zone.corp", Port: 22, User: "test"},
		{Name: "alias", Host: "alias", Port: 22, User: "test"},
	}
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}
	for _, server := range servers {
		if server.IdentityAgent != "~/Group Containers/agent.sock" {
			t.Errorf("%s has IdentityAgent %q, want the one from Host *", server.Name, server.IdentityAgent)
		}
	}
	if servers[1].Host != "10.0.0.1" {
		t.Errorf("alias has host %q, want its HostName", servers[1].Host)
	}
}

// An agent that can't be reached, like a 1Password agent set under Host * on
// a machine without it, doesn't fail the run: a server still connects with its
// identity file, as with ssh, and one with no other way is unreachable
func TestSetClientsWithoutReachableAgent(t *testing.T) {
	identity, pub, _ := writeKey(t, "")
	dead := filepath.Join(t.TempDir(), "agent.sock")
	t.Setenv("SSH_AUTH_SOCK", dead)

	port := startSSHServer(t, pub)
	servers := []dao.Server{
		{Name: "identity", Host: "127.0.0.1", Port: port, User: "test", IdentityFile: &identity, IdentityAgent: dead},
		{Name: "agent-only", Host: "127.0.0.1", Port: port, User: "test", IdentityAgent: dead},
		{Name: "env-agent-only", Host: "127.0.0.1", Port: port, User: "test"},
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true}

	numClients := len(servers) * 2
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
	if err != nil {
		t.Fatalf("an agent that can't be reached fails the run: %v", err)
	}
	t.Cleanup(runner.CleanupClients)

	if _, ok := runner.RemoteClients["identity"]; !ok {
		t.Errorf("the server doesn't connect with its identity file, unreachable servers are %+v", unreachable)
	}
	reasons := make(map[string]string)
	for _, u := range unreachable {
		reasons[u.Name] = u.Reason
	}
	for _, name := range []string{"agent-only", "env-agent-only"} {
		if !strings.Contains(reasons[name], "ssh-agent") || !strings.Contains(reasons[name], dead) {
			t.Errorf("%s is unreachable with %q, want the agent's error", name, reasons[name])
		}
	}
	if len(unreachable) != 2 {
		t.Errorf("unreachable servers are %+v, want the two with only the agent", unreachable)
	}
}

// writePubFile writes the .pub file next to an identity file, by which a key
// in the agent is matched to it
func writePubFile(t *testing.T, identity string, pub ssh.PublicKey) *string {
	t.Helper()
	pubFile := identity + ".pub"
	if err := os.WriteFile(pubFile, ssh.MarshalAuthorizedKey(pub), 0o600); err != nil {
		t.Fatal(err)
	}
	return &pubFile
}

// A key found in one server's agent isn't used by another server with the
// same identity file, which has another agent or none
func TestSetClientsKeepsAgentKeysPerServer(t *testing.T) {
	identity, pub, priv := writeKey(t, "secret")
	pubFile := writePubFile(t, identity, pub)
	startAgent(t, priv)
	sock := os.Getenv("SSH_AUTH_SOCK")

	port := startSSHServer(t, pub)
	servers := []dao.Server{
		{Name: "agent", Host: "127.0.0.1", Port: port, User: "test", IdentityFile: &identity, PubFile: pubFile, IdentityAgent: sock},
		{Name: "no-agent", Host: "127.0.0.1", Port: port, User: "test", IdentityFile: &identity, PubFile: pubFile, IdentityAgent: "none"},
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true}

	numClients := len(servers) * 2
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, numClients, make(chan Client, numClients), make(chan ErrConnect, numClients))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)

	if _, ok := runner.RemoteClients["agent"]; !ok {
		t.Errorf("the server doesn't connect with its agent's key, unreachable servers are %+v", unreachable)
	}
	if len(unreachable) != 1 || unreachable[0].Name != "no-agent" || !strings.Contains(unreachable[0].Reason, "needs a passphrase") {
		t.Errorf("unreachable servers are %+v, want no-agent, whose key needs a passphrase", unreachable)
	}
}

// A server whose agent can't be reached and whose key needs a passphrase is
// unreachable with both reasons
func TestSetClientsPassphraseReasonNamesAgent(t *testing.T) {
	identity, pub, _ := writeKey(t, "secret")
	dead := filepath.Join(t.TempDir(), "agent.sock")
	servers := []dao.Server{{Name: "remote", Host: "127.0.0.1", Port: startSSHServer(t, pub), User: "test", IdentityFile: &identity, IdentityAgent: dead}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true}

	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)

	if len(unreachable) != 1 || !strings.Contains(unreachable[0].Reason, "needs a passphrase") || !strings.Contains(unreachable[0].Reason, dead) {
		t.Errorf("unreachable servers are %+v, want remote, with the passphrase and the agent", unreachable)
	}
}

// startSilentAgent serves a socket that accepts connections and never
// answers, like a hung agent app, and returns its path
func startSilentAgent(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sake")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "agent.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var conns []net.Conn
	var mu sync.Mutex
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()
	return sock
}

// An agent that never answers makes its servers unreachable once
// default_timeout passes, instead of hanging the run
func TestSetClientsAgentTimesOut(t *testing.T) {
	_, pub, _ := writeKey(t, "")
	sock := startSilentAgent(t)
	servers := []dao.Server{{Name: "remote", Host: "127.0.0.1", Port: startSSHServer(t, pub), User: "test", IdentityAgent: sock}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 1, DisableVerifyHost: true}, NoPrompt: true}

	type result struct {
		unreachable []ErrConnect
		err         error
	}
	done := make(chan result, 1)
	go func() {
		unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
		done <- result{unreachable, err}
	}()
	select {
	case r := <-done:
		t.Cleanup(runner.CleanupClients)
		if r.err != nil {
			t.Fatal(r.err)
		}
		if len(r.unreachable) != 1 || !strings.Contains(r.unreachable[0].Reason, "ssh-agent") {
			t.Errorf("unreachable servers are %+v, want remote, with the agent's timeout", r.unreachable)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("an agent that never answers hangs the run")
	}
}

// The identity file's key is offered first, also when it's in the agent with
// more keys than the server's MaxAuthTries (6), which would end the login
// before the agent's order reaches it
func TestSetClientsOffersIdentityKeyFirst(t *testing.T) {
	var privs []ed25519.PrivateKey
	for i := 0; i < 6; i++ {
		_, _, priv := writeKey(t, "")
		privs = append(privs, priv)
	}
	identity, pub, priv := writeKey(t, "")
	pubFile := writePubFile(t, identity, pub)
	privs = append(privs, priv)
	startAgent(t, privs...)

	servers := []dao.Server{{Name: "remote", Host: "127.0.0.1", Port: startSSHServer(t, pub), User: "test", IdentityFile: &identity, PubFile: pubFile}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true}

	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)
	if len(unreachable) > 0 {
		t.Errorf("the server is unreachable: %+v", unreachable)
	}
}

// A server whose agent can't be reached, and which then refuses its identity
// file, is unreachable with the agent's error, which may be the cause
func TestSetClientsRefusedReasonNamesAgent(t *testing.T) {
	identity, _, _ := writeKey(t, "")
	_, authorized, _ := writeKey(t, "")
	dead := filepath.Join(t.TempDir(), "agent.sock")
	servers := []dao.Server{{Name: "remote", Host: "127.0.0.1", Port: startSSHServer(t, authorized), User: "test", IdentityFile: &identity, IdentityAgent: dead}}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true}

	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)
	if len(unreachable) != 1 || !strings.Contains(unreachable[0].Reason, "unable to authenticate") || !strings.Contains(unreachable[0].Reason, dead) {
		t.Errorf("unreachable servers are %+v, want remote, refused, with the agent's error", unreachable)
	}
}

// ParseServers matches Match host against the HostName, and Match user
// against the user from the ssh config, else from sake
func TestParseServersMatchesHostNameAndUser(t *testing.T) {
	sshConfig := filepath.Join(t.TempDir(), "config")
	content := "Host alias\n  HostName vm.work\n  User deploy\n\nMatch host *.work user deploy\n  IdentityAgent /work.sock\nMatch user admin\n  IdentityAgent /admin.sock\n"
	if err := os.WriteFile(sshConfig, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	servers := []dao.Server{
		{Name: "alias", Host: "alias", Port: 22, User: "root"},
		{Name: "admin", Host: "10.0.0.1", Port: 22, User: "admin"},
	}
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"/work.sock", "/admin.sock"} {
		if got := servers[i].IdentityAgent; got != want {
			t.Errorf("%s has IdentityAgent %q, want %q", servers[i].Name, got, want)
		}
	}
}

// A bastion uses its own agent, not the server's: here the server has
// IdentityAgent none and the bastion only takes a key in the agent at
// SSH_AUTH_SOCK, which ssh uses for the bastion. A bastion that sets its own
// IdentityAgent gets that agent.
func TestBastionUsesItsOwnAgent(t *testing.T) {
	identity, serverPub, _ := writeKey(t, "")
	_, bastionPub, bastionPriv := writeKey(t, "")
	startAgent(t, bastionPriv)
	sock := os.Getenv("SSH_AUTH_SOCK")
	bastionPort := startSSHServer(t, bastionPub)
	serverPort := startSSHServer(t, serverPub)
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}

	tests := []struct {
		name         string
		authSock     string
		bastionAgent string
		serverAgent  string
	}{
		{"SSH_AUTH_SOCK for the bastion", sock, "", "none"},
		{"the bastion's IdentityAgent", filepath.Join(t.TempDir(), "dead.sock"), sock, "none"},
	}
	for _, tt := range tests {
		t.Setenv("SSH_AUTH_SOCK", tt.authSock)
		server := dao.Server{
			Name: "behind", Host: "127.0.0.1", Port: serverPort, User: "test",
			IdentityFile: &identity, IdentityAgent: tt.serverAgent,
			Bastions: []dao.Bastion{{Host: "127.0.0.1", Port: bastionPort, User: "test", IdentityAgent: tt.bastionAgent}},
		}
		runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}
		unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := runner.RemoteClients["behind"]; !ok {
			t.Errorf("%s: the server isn't reachable through its bastion: %+v", tt.name, unreachable)
		}
		runner.CleanupClients()
	}
}

// ParseServers gives a bastion the IdentityAgent of its own host as written,
// and doesn't change a bastion slice that servers share, like the config's
// across the tasks of a run, so the next one still finds the alias
func TestParseServersBastionAgent(t *testing.T) {
	sshConfig := filepath.Join(t.TempDir(), "config")
	content := "Host jump\n  HostName 10.0.0.9\n  IdentityAgent /jump.sock\n\nHost behind\n  ProxyJump jump\n\nHost *\n  IdentityAgent /b.sock\n"
	if err := os.WriteFile(sshConfig, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	shared := []dao.Bastion{{Host: "jump", User: "test", Port: 22}}
	servers := []dao.Server{
		{Name: "a", Host: "10.0.0.1", Port: 22, User: "test", Bastions: shared},
		{Name: "b", Host: "10.0.0.2", Port: 22, User: "test", Bastions: shared},
		{Name: "behind", Host: "behind", Port: 22, User: "test"},
	}
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}
	for _, server := range servers {
		if len(server.Bastions) != 1 {
			t.Fatalf("%s has bastions %+v, want one", server.Name, server.Bastions)
		}
		if b := server.Bastions[0]; b.Host != "10.0.0.9" || b.IdentityAgent != "/jump.sock" {
			t.Errorf("%s has bastion %+v, want host 10.0.0.9 with IdentityAgent /jump.sock", server.Name, b)
		}
	}
	if shared[0].Host != "jump" {
		t.Errorf("the shared bastion is changed to %+v", shared[0])
	}
}

// ParseServers finds a server's Host section whatever its case, as ssh does
func TestParseServersIgnoresHostCase(t *testing.T) {
	sshConfig := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(sshConfig, []byte("Host myhost\n  HostName 10.0.0.5\n  User deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	servers := []dao.Server{{Name: "a", Host: "MyHost", Port: 22, User: "root"}}
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}
	if servers[0].Host != "10.0.0.5" || servers[0].User != "deploy" {
		t.Errorf("server is %s@%s, want deploy@10.0.0.5", servers[0].User, servers[0].Host)
	}

	// A section without a HostName keeps the host as written, as known_hosts
	// may have it so
	if err := os.WriteFile(sshConfig, []byte("Host MyHost\n  User deploy\n\nHost Behind\n  ProxyJump Jump\n\nHost Jump\n  User test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	servers = []dao.Server{
		{Name: "a", Host: "MyHost", Port: 22, User: "root"},
		{Name: "b", Host: "Behind", Port: 22, User: "root"},
		{Name: "c", Host: "10.0.0.6", Port: 22, User: "root", Bastions: []dao.Bastion{{Host: "Jump", Port: 22, User: "root"}}},
	}
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}
	if servers[0].Host != "MyHost" || servers[0].User != "deploy" {
		t.Errorf("server is %s@%s, want deploy@MyHost", servers[0].User, servers[0].Host)
	}
	for _, server := range servers[1:] {
		if len(server.Bastions) != 1 || server.Bastions[0].Host != "Jump" || server.Bastions[0].User != "test" {
			t.Errorf("%s has bastions %+v, want test@Jump", server.Name, server.Bastions)
		}
	}
}

// Each hop of a ProxyJump list is resolved with its own section, as in ssh,
// where a user or port the hop sets wins, and ProxyJump none is no bastion
func TestParseServersProxyJumpList(t *testing.T) {
	jumpKey, jumpPub, _ := writeKey(t, "")
	writePubFile(t, jumpKey, jumpPub)
	sshConfig := filepath.Join(t.TempDir(), "config")
	content := `
Host jump1
  HostName 10.0.0.1
  User j1
  Port 2201
  IdentityFile ` + jumpKey + `
Host jump2
  HostName 10.0.0.2
  User j2
Host behind
  ProxyJump jump1,admin@jump2:2202,10.0.0.3,ssh://jump1
Host direct
  ProxyJump none
Host broken
  ProxyJump jump1,bad/host
Host *
  ProxyJump jump1
`
	if err := os.WriteFile(sshConfig, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	servers := []dao.Server{
		{Name: "behind", Host: "behind", Port: 2222, User: "test"},
		{Name: "direct", Host: "direct", Port: 22, User: "test"},
		{Name: "broken", Host: "broken", Port: 22, User: "test"},
	}
	errConnects, err := ParseServers(&sshConfig, &servers, &core.RunFlags{User: "flag"}, "inventory")
	if err != nil {
		t.Fatal(err)
	}

	// A hop that sets no user or port is on port 22 and the local user's, as
	// in ssh, not the server's, nor --user's
	local, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	want := []dao.Bastion{
		{Host: "10.0.0.1", User: "j1", Port: 2201},
		{Host: "10.0.0.2", User: "admin", Port: 2202},
		{Host: "10.0.0.3", User: local.Username, Port: 22},
		{Host: "10.0.0.1", User: "j1", Port: 2201},
	}
	got := servers[0].Bastions
	if len(got) != len(want) {
		t.Fatalf("behind has bastions %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Host != want[i].Host || got[i].User != want[i].User || got[i].Port != want[i].Port {
			t.Errorf("behind's bastion %d is %s@%s:%d, want %s@%s:%d", i, got[i].User, got[i].Host, got[i].Port, want[i].User, want[i].Host, want[i].Port)
		}
	}
	if got[0].IdentityFile == nil || *got[0].IdentityFile != jumpKey || got[0].PubFile == nil {
		t.Errorf("jump1 has IdentityFile %v, want %s with its .pub", got[0].IdentityFile, jumpKey)
	}
	// ssh gets the alias, to apply the section itself
	if got[0].Alias != "jump1" || got[2].Alias != "10.0.0.3" {
		t.Errorf("the bastions' aliases are %q and %q, want jump1 and 10.0.0.3", got[0].Alias, got[2].Alias)
	}
	if got[1].IdentityFile != nil {
		t.Errorf("jump2 has IdentityFile %s, want none", *got[1].IdentityFile)
	}

	if len(servers[1].Bastions) != 0 {
		t.Errorf("direct has bastions %+v, want none for ProxyJump none", servers[1].Bastions)
	}
	if len(errConnects) != 1 || errConnects[0].Name != "broken" {
		t.Errorf("unreachable servers are %+v, want broken, with a hop it can't read", errConnects)
	}

	// A bastion set in sake keeps the user and port it sets when its
	// section has none, and gets them from its section otherwise
	servers = []dao.Server{{Name: "sake", Host: "10.0.0.7", Port: 22, User: "test", Bastions: []dao.Bastion{
		{Host: "jump2", User: "buser", Port: 2200},
		{Host: "jump1", User: "buser", Port: 2200},
	}}}
	// ... but a user and port it writes win over its section's
	servers = append(servers, dao.Server{Name: "written", Host: "10.0.0.8", Port: 22, User: "test", Bastions: []dao.Bastion{
		{Host: "jump1", User: "bob", Port: 2210, UserSet: true, PortSet: true},
	}})
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []dao.Bastion{{Host: "10.0.0.2", User: "j2", Port: 2200}, {Host: "10.0.0.1", User: "j1", Port: 2201}} {
		if got := servers[0].Bastions[i]; got.Host != want.Host || got.User != want.User || got.Port != want.Port {
			t.Errorf("sake's bastion %d is %s@%s:%d, want %s@%s:%d", i, got.User, got.Host, got.Port, want.User, want.Host, want.Port)
		}
	}
	if got := servers[1].Bastions[0]; got.Host != "10.0.0.1" || got.User != "bob" || got.Port != 2210 {
		t.Errorf("the bastion with a written user and port is %s@%s:%d, want bob@10.0.0.1:2210", got.User, got.Host, got.Port)
	}
}

// --user and --identity-file win over the ssh config, as ssh -l and -i do
func TestParseServersFlagsWinOverSSHConfig(t *testing.T) {
	configKey, configPub, _ := writeKey(t, "")
	writePubFile(t, configKey, configPub)
	sshConfig := filepath.Join(t.TempDir(), "config")
	content := "Host a\n  HostName 10.0.0.5\n  User deploy\n  IdentityFile " + configKey + "\n"
	if err := os.WriteFile(sshConfig, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	servers := []dao.Server{{Name: "a", Host: "a", Port: 22, User: "root"}}
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}
	if servers[0].User != "deploy" || servers[0].IdentityFile == nil || *servers[0].IdentityFile != configKey {
		t.Errorf("without flags the server is %s with %v, want deploy with %s", servers[0].User, servers[0].IdentityFile, configKey)
	}

	servers = []dao.Server{{Name: "a", Host: "a", Port: 22, User: "root"}}
	flags := &core.RunFlags{User: "admin", IdentityFile: "/flag/id_ed25519"}
	if _, err := ParseServers(&sshConfig, &servers, flags, "inventory"); err != nil {
		t.Fatal(err)
	}
	if servers[0].User != "admin" || servers[0].IdentityFile == nil || *servers[0].IdentityFile != "/flag/id_ed25519" {
		t.Errorf("with flags the server is %s with %v, want admin with /flag/id_ed25519", servers[0].User, *servers[0].IdentityFile)
	}
}

// A bastion is offered the key of its own IdentityFile, which the server's
// identity file and agent don't have
func TestBastionUsesItsOwnIdentityFile(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	identity, serverPub, _ := writeKey(t, "")
	bastionKey, bastionPub, _ := writeKey(t, "")
	bastionPubFile := writePubFile(t, bastionKey, bastionPub)
	bastionPort := startSSHServer(t, bastionPub)
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}

	server := dao.Server{
		Name: "behind", Host: "127.0.0.1", Port: startSSHServer(t, serverPub), User: "test", IdentityFile: &identity,
		Bastions: []dao.Bastion{{Host: "127.0.0.1", Port: bastionPort, User: "test", IdentityFile: &bastionKey, PubFile: bastionPubFile}},
	}
	runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)
	if _, ok := runner.RemoteClients["behind"]; !ok {
		t.Errorf("the server isn't reachable through its bastion: %+v", unreachable)
	}
}

// --identity-file replaces the .pub file too, which the key is matched with
// in the agent, so a server's own key in the agent isn't used instead
func TestParseServersIdentityFileFlagReplacesPubFile(t *testing.T) {
	own, ownPub, _ := writeKey(t, "")
	ownPubFile := writePubFile(t, own, ownPub)
	flag, flagPub, _ := writeKey(t, "")
	flagPubFile := writePubFile(t, flag, flagPub)
	noPub, _, _ := writeKey(t, "")
	sshConfig := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(sshConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for file, want := range map[string]*string{flag: flagPubFile, noPub: nil} {
		servers := []dao.Server{{Name: "a", Host: "10.0.0.1", Port: 22, User: "root", IdentityFile: &own, PubFile: ownPubFile}}
		if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{IdentityFile: file}, "inventory"); err != nil {
			t.Fatal(err)
		}
		if got := servers[0].PubFile; (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("with --identity-file %s the .pub file is %v, want %v", file, got, want)
		}
	}
}

// ssh gets a bastion by its alias, so it applies the bastion's own section
func TestJumpHosts(t *testing.T) {
	got := jumpHosts([]dao.Bastion{
		{User: "j1", Host: "10.0.0.1", Alias: "jump1", Port: 2201},
		{User: "u", Host: "host", Port: 22},
	})
	if want := "j1@jump1:2201,u@host:22"; got != want {
		t.Errorf("jumpHosts is %q, want %q", got, want)
	}
}

// A bastion whose agent can't be reached still connects with its own
// IdentityFile, where the server uses its agent. Without it, the server is
// unreachable, and the reason has the agent of the server and of its bastion
// when both fail.
func TestSetClientsBastionAgentFailure(t *testing.T) {
	_, serverPub, serverPriv := writeKey(t, "")
	startAgent(t, serverPriv)
	bastionKey, bastionPub, _ := writeKey(t, "")
	bastionPubFile := writePubFile(t, bastionKey, bastionPub)
	bastionPort := startSSHServer(t, bastionPub)
	serverPort := startSSHServer(t, serverPub)
	deadBastion := filepath.Join(t.TempDir(), "bastion.sock")
	deadServer := filepath.Join(t.TempDir(), "server.sock")
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}

	connect := func(server dao.Server) (*Run, []ErrConnect) {
		t.Helper()
		runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}
		unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(runner.CleanupClients)
		return runner, unreachable
	}
	server := func(bastion dao.Bastion) dao.Server {
		bastion.Host, bastion.Port, bastion.User, bastion.IdentityAgent = "127.0.0.1", bastionPort, "test", deadBastion
		return dao.Server{Name: "behind", Host: "127.0.0.1", Port: serverPort, User: "test", Bastions: []dao.Bastion{bastion}}
	}

	runner, unreachable := connect(server(dao.Bastion{IdentityFile: &bastionKey, PubFile: bastionPubFile}))
	if _, ok := runner.RemoteClients["behind"]; !ok {
		t.Errorf("the server isn't reachable with its bastion's IdentityFile: %+v", unreachable)
	}

	_, unreachable = connect(server(dao.Bastion{}))
	if len(unreachable) != 1 || !strings.Contains(unreachable[0].Reason, deadBastion) {
		t.Errorf("unreachable servers are %+v, want behind, with its bastion's agent", unreachable)
	}

	broken := server(dao.Bastion{})
	broken.IdentityAgent = deadServer
	_, unreachable = connect(broken)
	if len(unreachable) != 1 || !strings.Contains(unreachable[0].Reason, deadServer) || !strings.Contains(unreachable[0].Reason, deadBastion) {
		t.Errorf("unreachable servers are %+v, want behind, with both agents", unreachable)
	}
}

// A bastion with no section of its own, like a bare IP, gets the settings of
// Host * as in ssh, and the first IdentityFile of its section that exists
func TestParseServersBastionWildcardAndIdentityFiles(t *testing.T) {
	corpKey, corpPub, _ := writeKey(t, "")
	writePubFile(t, corpKey, corpPub)
	jumpKey, jumpPub, _ := writeKey(t, "")
	writePubFile(t, jumpKey, jumpPub)
	sshConfig := filepath.Join(t.TempDir(), "config")
	content := "Host jump\n  IdentityFile /missing/key\n  IdentityFile " + jumpKey + "\n\nHost behind\n  ProxyJump 10.0.0.3,jump\n\nHost *\n  User admin\n  IdentityFile " + corpKey + "\n"
	if err := os.WriteFile(sshConfig, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	servers := []dao.Server{{Name: "behind", Host: "behind", Port: 22, User: "test"}}
	if _, err := ParseServers(&sshConfig, &servers, &core.RunFlags{}, "inventory"); err != nil {
		t.Fatal(err)
	}

	bastions := servers[0].Bastions
	if len(bastions) != 2 {
		t.Fatalf("behind has bastions %+v, want two", bastions)
	}
	if b := bastions[0]; b.Host != "10.0.0.3" || b.User != "admin" || b.IdentityFile == nil || *b.IdentityFile != corpKey {
		t.Errorf("the bastion by its IP is %+v, want the user and identity file of Host *", b)
	}
	if b := bastions[1]; b.IdentityFile == nil || *b.IdentityFile != jumpKey {
		t.Errorf("jump has IdentityFile %v, want %s, the first that exists", b.IdentityFile, jumpKey)
	}
}

// A server that can't be reached is told about its agent only when its login
// was refused, as a host that is down isn't due to the agent, and an agent
// that the server and its bastion share is told once
func TestSetClientsAgentReasons(t *testing.T) {
	identity, _, _ := writeKey(t, "")
	_, authorized, _ := writeKey(t, "")
	dead := filepath.Join(t.TempDir(), "agent.sock")
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	connect := func(server dao.Server) []ErrConnect {
		t.Helper()
		runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}
		unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(runner.CleanupClients)
		return unreachable
	}

	// A host that is down
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(closed.Addr().(*net.TCPAddr).Port)
	_ = closed.Close()
	unreachable := connect(dao.Server{Name: "down", Host: "127.0.0.1", Port: port, User: "test", IdentityFile: &identity, IdentityAgent: dead})
	if len(unreachable) != 1 || strings.Contains(unreachable[0].Reason, dead) {
		t.Errorf("unreachable servers are %+v, want down, without the agent", unreachable)
	}

	// The server and its bastion with the same dead agent
	unreachable = connect(dao.Server{
		Name: "behind", Host: "127.0.0.1", Port: startSSHServer(t, authorized), User: "test", IdentityAgent: dead,
		Bastions: []dao.Bastion{{Host: "127.0.0.1", Port: startSSHServer(t, authorized), User: "test", IdentityAgent: dead}},
	})
	if len(unreachable) != 1 || strings.Count(unreachable[0].Reason, dead) != 1 {
		t.Errorf("unreachable servers are %+v, want behind, with the agent once", unreachable)
	}
}

// Agents that never answer are waited for together, not one after another
func TestSetClientsDialsAgentsAtOnce(t *testing.T) {
	_, pub, _ := writeKey(t, "")
	port := startSSHServer(t, pub)
	var servers []dao.Server
	for i := range 3 {
		servers = append(servers, dao.Server{Name: fmt.Sprintf("remote%d", i), Host: "127.0.0.1", Port: port, User: "test", IdentityAgent: startSilentAgent(t)})
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	runner := &Run{Servers: servers, Task: task, Config: dao.Config{DefaultTimeout: 1, DisableVerifyHost: true}, NoPrompt: true}

	start := time.Now()
	unreachable, err := runner.SetClients(task, &core.RunFlags{}, 6, make(chan Client, 6), make(chan ErrConnect, 6))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.CleanupClients)
	if len(unreachable) != 3 {
		t.Errorf("unreachable servers are %+v, want all 3, for their agents", unreachable)
	}
	if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
		t.Errorf("3 agents that never answer took %v, want about the default_timeout of 1s", elapsed)
	}
}
