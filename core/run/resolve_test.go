//go:build !windows

package run

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
)

// unresolvable is a name no DNS server knows, as .invalid is reserved
const unresolvable = "sake-test-host.invalid"

// fakeGetent puts a getent that runs script first in PATH
func fakeGetent(t *testing.T, script string) {
	t.Helper()
	// A resolver that hijacks unknown names would resolve it
	if _, err := net.LookupHost(unresolvable); err == nil {
		t.Skip(unresolvable + " resolves on this network")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "getent"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestParseGetentHosts(t *testing.T) {
	got := parseGetentHosts(`192.168.122.244 STREAM host1vm
192.168.122.244 DGRAM
192.168.122.244 RAW
fe80::1%eth0    STREAM host1vm
2001:db8::1     STREAM

not an address  STREAM
`)
	want := []string{"192.168.122.244", "fe80::1%eth0", "2001:db8::1"}
	if !slices.Equal(got, want) {
		t.Errorf("parseGetentHosts = %q, want %q", got, want)
	}
}

// A server whose name only the system's resolver knows, like a libvirt VM, is
// reachable: sake asks getent when Go can't resolve it
func TestSetClientsResolvesWithGetent(t *testing.T) {
	identity, pub, _ := writeKey(t, "")
	port := startSSHServer(t, pub)
	fakeGetent(t, `[ "$1 $2" = "ahosts `+unresolvable+`" ] && echo "127.0.0.1 STREAM `+unresolvable+`" && echo "127.0.0.1 DGRAM"`)

	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	connect := func() (*Run, []ErrConnect) {
		t.Helper()
		server := dao.Server{Name: "vm", Host: unresolvable, Port: port, User: "test", IdentityFile: &identity, IdentityAgent: "none"}
		runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}
		unreachable, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(runner.CleanupClients)
		return runner, unreachable
	}

	runner, unreachable := connect()
	if _, ok := runner.RemoteClients["vm"]; !ok {
		t.Errorf("the host that getent resolves isn't reachable: %+v", unreachable)
	}

	// Also without a Canceler, which dials differently
	conn, err := dialHost(t.Context(), &net.Dialer{Timeout: 5 * time.Second}, "tcp", net.JoinHostPort(unresolvable, strconv.Itoa(int(port))))
	if err != nil {
		t.Errorf("dialHost = %v, want a connection", err)
	} else {
		_ = conn.Close()
	}
}

// Without a getent, or one that finds nothing, the reason is Go's own
func TestDialHostKeepsTheErrorWithoutGetent(t *testing.T) {
	for name, script := range map[string]string{
		"not found": "exit 2",
		"no output": "exit 0",
		"garbage":   "echo nothing useful",
	} {
		t.Run(name, func(t *testing.T) {
			fakeGetent(t, script)
			_, err := dialHost(t.Context(), &net.Dialer{Timeout: 5 * time.Second}, "tcp", net.JoinHostPort(unresolvable, "22"))
			if err == nil || !strings.Contains(err.Error(), "lookup "+unresolvable) {
				t.Errorf("dialHost error = %v, want the lookup failure", err)
			}
		})
	}

	t.Run("no getent", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := dialHost(t.Context(), &net.Dialer{Timeout: 5 * time.Second}, "tcp", net.JoinHostPort(unresolvable, "22"))
		if err == nil || !strings.Contains(err.Error(), "lookup "+unresolvable) {
			t.Errorf("dialHost error = %v, want the lookup failure", err)
		}
	})
}

// A name that isn't one is never given to getent, which would read it as an
// option, and getent has a time limit
func TestGetentLookupLimits(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "called")
	fakeGetent(t, "touch "+marker+"; echo '127.0.0.1 STREAM'")
	for _, host := range []string{"-s", "a b", "a/b", ""} {
		if got := getentLookup(t.Context(), host, time.Second); len(got) != 0 {
			t.Errorf("getentLookup(%q) = %q, want none", host, got)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("getent was run for a name that isn't one")
	}

	fakeGetent(t, "sleep 30")
	start := time.Now()
	if got := getentLookup(t.Context(), "slow", 300*time.Millisecond); len(got) != 0 || time.Since(start) > 5*time.Second {
		t.Errorf("getentLookup = %q after %v, want none, after about 300ms", got, time.Since(start))
	}
}

// dialSSH, which dials without a Canceler, also asks getent: the connection
// is made, and only the login, which this config has no key for, fails
func TestDialSSHResolvesWithGetent(t *testing.T) {
	_, pub, _ := writeKey(t, "")
	port := startSSHServer(t, pub)
	fakeGetent(t, `echo "127.0.0.1 STREAM `+unresolvable+`"`)

	config := &ssh.ClientConfig{User: "test", HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second}
	_, err := dialSSH("tcp", net.JoinHostPort(unresolvable, strconv.Itoa(int(port))), config)
	if err == nil || strings.Contains(err.Error(), "lookup") || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Errorf("dialSSH error = %v, want a failed login after connecting", err)
	}
}

// A name nobody knows, like a typo, is reported after getentMaxTime at most,
// where the timeout would allow more
func TestDialHostCapsGetent(t *testing.T) {
	previous := getentMaxTime
	getentMaxTime = 300 * time.Millisecond
	t.Cleanup(func() { getentMaxTime = previous })
	fakeGetent(t, "sleep 30")

	start := time.Now()
	_, err := dialHost(t.Context(), &net.Dialer{Timeout: 30 * time.Second}, "tcp", net.JoinHostPort(unresolvable, "22"))
	if err == nil || !strings.Contains(err.Error(), "lookup "+unresolvable) || time.Since(start) > 5*time.Second {
		t.Errorf("dialHost = %v after %v, want the lookup failure, after about 300ms", err, time.Since(start))
	}
}

// With several addresses, the first one's error is reported, and only those
// the network can dial are tried
func TestDialHostAddresses(t *testing.T) {
	// A port nothing listens on
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	_ = l.Close()

	fakeGetent(t, `printf '127.0.0.1 STREAM x\n127.0.0.2 STREAM x\n::1 STREAM x\n'`)
	_, err = dialHost(t.Context(), &net.Dialer{Timeout: 5 * time.Second}, "tcp", net.JoinHostPort(unresolvable, port))
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1:"+port) {
		t.Errorf("dialHost error = %v, want the one of 127.0.0.1", err)
	}

	// Only IPv4 addresses for tcp6: nothing to dial, so Go's error
	fakeGetent(t, `printf '127.0.0.1 STREAM x\n'`)
	_, err = dialHost(t.Context(), &net.Dialer{Timeout: 5 * time.Second}, "tcp6", net.JoinHostPort(unresolvable, port))
	if err == nil || !strings.Contains(err.Error(), "lookup "+unresolvable) {
		t.Errorf("dialHost error = %v, want the lookup failure", err)
	}
}
