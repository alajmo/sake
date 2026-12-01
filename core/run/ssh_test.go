package run

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
)

// writeKey writes a new private key, encrypted if passphrase isn't empty, and
// returns its path and public key
func writeKey(t *testing.T, passphrase string) (string, ssh.PublicKey) {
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
	return path, sshPub
}

// Without a prompt, a known host passes, and an unknown host fails without
// being added to the known hosts
func TestVerifyHostNoPrompt(t *testing.T) {
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, knownKey := writeKey(t, "")
	_, unknownKey := writeKey(t, "")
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
	identity, _ := writeKey(t, "secret")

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
