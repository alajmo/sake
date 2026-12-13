//go:build !windows

package run

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
)

func TestCheckDirNoSearchPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can enter any directory")
	}

	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	err := checkDir(dir)
	if err == nil || !strings.Contains(err.Error(), "chdir "+dir+": permission denied") {
		t.Fatalf("checkDir(%q) = %v, want a chdir permission denied error", dir, err)
	}
}

// alive reports whether the process pid runs (a zombie doesn't)
func alive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	_, state, _ := strings.Cut(string(stat), ") ")
	return !strings.HasPrefix(state, "Z")
}

// startSleeper runs a command that starts `sleep 30` in the background, and
// returns the client and the pid of sleep
func startSleeper(t *testing.T, ownProcessGroup bool) (*LocalhostClient, int) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "pid")
	client := &LocalhostClient{Sessions: []LocalSession{{}}, OwnProcessGroup: ownProcessGroup}
	if err := client.Run(0, Cmd{Shell: "sh -c", Cmd: fmt.Sprintf("sleep 30 & echo $! > %s; wait", pidFile)}); err != nil {
		t.Fatal(err)
	}

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(pidFile)
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
			return client, pid
		}
		if time.Now().After(deadline) {
			t.Fatal("the command didn't start sleep")
		}
	}
}

// StopLocalCommands stops a command started in its own process group, with
// the processes it started, and leaves other commands (the CLI's) alone
func TestStopLocalCommands(t *testing.T) {
	other, otherSleep := startSleeper(t, false)
	t.Cleanup(func() {
		_ = syscall.Kill(otherSleep, syscall.SIGKILL)
		_ = other.Sessions[0].cmd.Process.Kill()
		_ = other.Wait(0)
	})
	client, sleep := startSleeper(t, true)
	t.Cleanup(resetStopLocalCommands)

	// Like a run, which waits for its commands
	done := make(chan error, 1)
	go func() { done <- client.Wait(0) }()

	StopLocalCommands()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the command still runs")
	}
	for deadline := time.Now().Add(5 * time.Second); alive(sleep); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the command's sleep still runs")
		}
	}

	if !alive(otherSleep) {
		t.Error("a command not in its own process group is stopped")
	}

	// sake is quitting, so no more commands start
	if err := client.Run(0, Cmd{Shell: "sh -c", Cmd: "true"}); err == nil {
		_ = client.Wait(0)
		t.Error("a command starts after StopLocalCommands")
	}
}

// resetStopLocalCommands lets commands start again after StopLocalCommands
func resetStopLocalCommands() {
	ownGroupCmds.Lock()
	ownGroupCmds.stopped = false
	ownGroupCmds.Unlock()
}

// A command in its own process group is in its own session too, without
// sake's terminal, so reading the terminal fails instead of stopping it
func TestOwnProcessGroupSession(t *testing.T) {
	client, _ := startSleeper(t, true)
	t.Cleanup(func() {
		StopLocalCommands()
		_ = client.Wait(0)
		resetStopLocalCommands()
	})

	pid := client.Sessions[0].cmd.Process.Pid
	if sid, err := unix.Getsid(pid); err != nil || sid != pid {
		t.Errorf("command's session is %d (%v), want its own, %d", sid, err, pid)
	}
}

// Canceling a run stops its local commands, with the processes they started,
// and keeps it from starting more
func TestCancelerStopsLocalCommands(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	canceler := NewCanceler()
	client := &LocalhostClient{Sessions: []LocalSession{{}}, OwnProcessGroup: true, Canceler: canceler}
	if err := client.Run(0, Cmd{Shell: "sh -c", Cmd: fmt.Sprintf("sleep 30 & echo $! > %s; wait", pidFile)}); err != nil {
		t.Fatal(err)
	}
	var sleep int
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(pidFile)
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
			sleep = pid
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the command didn't start sleep")
		}
	}

	canceler.Cancel()

	done := make(chan error, 1)
	go func() { done <- client.Wait(0) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the command still runs")
	}
	for deadline := time.Now().Add(5 * time.Second); alive(sleep); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the command's sleep still runs")
		}
	}

	if err := client.Run(0, Cmd{Shell: "sh -c", Cmd: "true"}); !errors.Is(err, ErrCanceled) {
		if err == nil {
			_ = client.Wait(0)
		}
		t.Errorf("a command after Cancel gives %v, want ErrCanceled", err)
	}
}

// A command that ignores SIGTERM gets SIGKILL after killGrace, when its run
// is canceled and when sake quits
func TestStopKillsCommandsIgnoringTerm(t *testing.T) {
	previous := killGrace.Load()
	killGrace.Store(int64(200 * time.Millisecond))
	t.Cleanup(func() { killGrace.Store(previous) })

	start := func(canceler *Canceler) *LocalhostClient {
		t.Helper()
		client := &LocalhostClient{Sessions: []LocalSession{{}}, OwnProcessGroup: true, Canceler: canceler}
		// sleep inherits the ignored SIGTERM
		if err := client.Run(0, Cmd{Shell: "sh -c", Cmd: "trap '' TERM; sleep 30"}); err != nil {
			t.Fatal(err)
		}
		// Let sh set the trap
		time.Sleep(100 * time.Millisecond)
		return client
	}
	ended := func(client *LocalhostClient) bool {
		done := make(chan error, 1)
		go func() { done <- client.Wait(0) }()
		select {
		case <-done:
			return true
		case <-time.After(5 * time.Second):
			return false
		}
	}

	canceler := NewCanceler()
	canceled := start(canceler)
	canceler.Cancel()
	if !ended(canceled) {
		t.Error("a canceled command that ignores SIGTERM still runs")
	}

	t.Cleanup(resetStopLocalCommands)
	quit := start(nil)
	StopLocalCommands()
	if !ended(quit) {
		t.Error("a command that ignores SIGTERM still runs after StopLocalCommands")
	}
}

// A local shell with several flags gets each as its own argument
func TestLocalShellWithSeveralFlags(t *testing.T) {
	client := &LocalhostClient{Sessions: []LocalSession{{}}}
	if err := client.Run(0, Cmd{Shell: "sh -e -c", Cmd: "echo ok"}); err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(client.Stdout(0))
	stderr, _ := io.ReadAll(client.Stderr(0))
	if err := client.Wait(0); err != nil {
		t.Fatalf("shell `sh -e -c` failed: %v: %s", err, stderr)
	}
	if string(out) != "ok\n" {
		t.Errorf("shell `sh -e -c` printed %q, want %q", out, "ok\n")
	}
}

// A tty task's env replaces the user's variables of the same name, as
// getenv returns the first one
func TestOverrideEnv(t *testing.T) {
	env := []string{"PATH=/usr/bin", "LANG=C", "HOME=/home/me"}
	got := overrideEnv(env, []string{"LANG=en_US.UTF-8", "FOO=bar"})
	want := []string{"PATH=/usr/bin", "HOME=/home/me", "LANG=en_US.UTF-8", "FOO=bar"}
	if !slices.Equal(got, want) {
		t.Errorf("overrideEnv() = %q, want %q", got, want)
	}
	if env[1] != "LANG=C" {
		t.Errorf("overrideEnv() changed its input to %q", env)
	}
}

// A shell with no program fails the command instead of panicking
func TestLocalShellWithoutProgram(t *testing.T) {
	client := &LocalhostClient{Sessions: []LocalSession{{}}}
	if err := client.Run(0, Cmd{Shell: "  ", Cmd: "echo ok"}); err == nil {
		_ = client.Wait(0)
		t.Fatal("a command started with a blank shell")
	}
}

// A quoted path with spaces in the shell is one argument, as on a remote
// server, whose shell parses the setting
func TestLocalShellQuotedPathWithSpaces(t *testing.T) {
	script := filepath.Join(t.TempDir(), "my wrapper.sh")
	if err := os.WriteFile(script, []byte("echo \"wrapped: $1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	client := &LocalhostClient{Sessions: []LocalSession{{}}}
	if err := client.Run(0, Cmd{Shell: "sh '" + script + "'", Cmd: "hi"}); err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(client.Stdout(0))
	stderr, _ := io.ReadAll(client.Stderr(0))
	if err := client.Wait(0); err != nil {
		t.Fatalf("the quoted shell failed: %v: %s", err, stderr)
	}
	if string(out) != "wrapped: hi\n" {
		t.Errorf("printed %q, want %q", out, "wrapped: hi\n")
	}
}

// sake ssh gives ssh sake's ssh config, so the alias of a jump host is found
// in it, also in a file ssh doesn't read by default
func TestSSHArgsUseSSHConfig(t *testing.T) {
	server := dao.Server{Host: "10.0.0.5", User: "u", Port: 22, Bastions: []dao.Bastion{{User: "j", Host: "10.0.0.1", Alias: "jump1", Port: 22}}}
	args := sshArgs(server, true, "", "/team/ssh_config")
	if !slices.Contains(args, "-F") || args[slices.Index(args, "-F")+1] != "/team/ssh_config" {
		t.Errorf("ssh gets %q, want -F /team/ssh_config", args)
	}
	if i := slices.Index(args, "-J"); i == -1 || args[i+1] != "j@jump1:22" {
		t.Errorf("ssh gets %q, want -J j@jump1:22", args)
	}
	if args := sshArgs(server, true, "", ""); slices.Contains(args, "-F") {
		t.Errorf("ssh gets %q, want no -F without an ssh config", args)
	}
}

// ssh gets the server by its HostName, so it can't find the ProxyCommand of
// the server's own section: sake gives it, unless a jump host is used
func TestSSHArgsProxyCommand(t *testing.T) {
	server := dao.Server{Host: "i-abc", User: "u", Port: 22, ProxyCommand: "nc %h %p"}
	args := sshArgs(server, true, "", "")
	if i := slices.Index(args, "-o"); i == -1 || !slices.Contains(args, "ProxyCommand=nc %h %p") {
		t.Errorf("ssh gets %q, want -o ProxyCommand=nc %%h %%p", args)
	}
	server.Bastions = []dao.Bastion{{User: "j", Host: "10.0.0.1", Alias: "jump1", Port: 22}}
	for _, arg := range sshArgs(server, true, "", "") {
		if strings.HasPrefix(arg, "ProxyCommand=") {
			t.Errorf("ssh gets %q, want no ProxyCommand with a jump host", arg)
		}
	}
}

// A ProxyCommand that ignores SIGTERM is killed by the end of the run, not
// left running when sake exits
func TestProxyCommandIgnoringSIGTERMIsKilled(t *testing.T) {
	skipWithoutShell(t)
	previous := killGrace.Load()
	killGrace.Store(int64(300 * time.Millisecond))
	t.Cleanup(func() { killGrace.Store(previous) })

	identity, pub, _ := writeKey(t, "")
	port := startSSHServer(t, pub)
	pidFile := filepath.Join(t.TempDir(), "pid")
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "true"}}, Spec: dao.DEFAULT_SPEC}
	// The helper ends on SIGTERM, but the shell, which ignores it, keeps
	// running after, so only SIGKILL ends it
	command := "trap '' TERM; echo $$ > " + pidFile + "; " + helperCommand("SAKE_PROXY_LINGER=1") + "; while :; do sleep 0.1; done"
	server := dao.Server{Name: "remote", Host: "127.0.0.1", Port: port, User: "test", IdentityFile: &identity, IdentityAgent: "none", ProxyCommand: command}
	runner := &Run{Servers: []dao.Server{server}, Task: task, Config: dao.Config{DefaultTimeout: 5, DisableVerifyHost: true}, NoPrompt: true, Canceler: NewCanceler()}
	if _, err := runner.SetClients(task, &core.RunFlags{}, 2, make(chan Client, 2), make(chan ErrConnect, 2)); err != nil {
		t.Fatal(err)
	}
	if _, ok := runner.RemoteClients["remote"]; !ok {
		t.Fatal("the server isn't reachable")
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))

	runner.CleanupClients()
	// No polling: the command is gone when the cleanup returns
	if process, _ := os.FindProcess(pid); process.Signal(syscall.Signal(0)) == nil {
		t.Error("the ProxyCommand is still running after CleanupClients")
	}
}

// A fake sudo checks that the quoting of a become command survives the login
// shell and sudo's sh, with quotes in the env, the directory and the command,
// and that the env is read from stdin.
func TestBecomeCmdStringRuns(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "sudo.log")
	fake := "#!/bin/sh\nprintf '%s\\n' \"$*\" > " + log + "\nwhile [ \"$1\" != -- ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := filepath.Join(t.TempDir(), "it's a dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, shell := range []string{"", "bash -c", "sh -e -c"} {
		env := []string{"FOO=it's \"q\" $HOME\nsecond line"}
		line := remoteCmdString(env, dir, shell, `printf '%s|%s\n' "$FOO" "$(pwd)"`, &Become{User: "deploy", Prompt: "[p]"})
		cmd := exec.Command("sh", "-c", line)
		cmd.Stdin = strings.NewReader(becomeEnv(env))
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("shell %q: %v: %s", shell, err, out)
		}
		want := "it's \"q\" $HOME\nsecond line|" + dir + "\n"
		if string(out) != want {
			t.Errorf("shell %q: got %q, want %q", shell, out, want)
		}
	}

	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), "-S -p [p] -u deploy -H -- sh -c ") {
		t.Errorf("sudo got %q", got)
	}
}
