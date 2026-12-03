package views

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/alajmo/sake/core/dao"
)

// SSH from the TUI checks the host key as `sake run` and `sake ssh` do
func TestSSHArgsCheckHostKey(t *testing.T) {
	server := dao.Server{Name: "web", Host: "10.0.0.1", User: "deploy", Port: 2222}

	tests := []struct {
		name   string
		config dao.Config
		env    string
		want   []string
	}{
		{"known hosts file", dao.Config{KnownHostsFile: "/config/known_hosts"}, "",
			[]string{"-o", "UserKnownHostsFile=/config/known_hosts", "-p", "2222", "deploy@10.0.0.1"}},
		{"SAKE_KNOWN_HOSTS_FILE", dao.Config{KnownHostsFile: "/config/known_hosts"}, "/env/known_hosts",
			[]string{"-o", "UserKnownHostsFile=/env/known_hosts", "-p", "2222", "deploy@10.0.0.1"}},
		{"disable_verify_host", dao.Config{KnownHostsFile: "/config/known_hosts", DisableVerifyHost: true}, "",
			[]string{"-o", "StrictHostKeyChecking=no", "-p", "2222", "deploy@10.0.0.1"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SAKE_KNOWN_HOSTS_FILE", tt.env)
			if tt.env == "" {
				if err := os.Unsetenv("SAKE_KNOWN_HOSTS_FILE"); err != nil {
					t.Fatal(err)
				}
			}
			args, err := sshArgs(server, &tt.config)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(args, tt.want) {
				t.Errorf("ssh args are %q, want %q", args, tt.want)
			}
		})
	}
}

// Only ssh's own failure, exit status 255, or ssh not starting is an error,
// not the status of the session's last command
func TestSSHFailed(t *testing.T) {
	for _, tt := range []struct {
		cmd    *exec.Cmd
		failed bool
	}{
		{exec.Command("sh", "-c", "exit 0"), false},
		{exec.Command("sh", "-c", "exit 1"), false},
		{exec.Command("sh", "-c", "exit 255"), true},
		{exec.Command("/nonexistent/ssh"), true},
	} {
		if err := sshFailed(tt.cmd.Run()); (err != nil) != tt.failed {
			t.Errorf("%v gives %v, want failed %v", tt.cmd.Args, err, tt.failed)
		}
	}
}

// SSH from the TUI uses the SSH config's host name, user and port, as
// `sake ssh` does
func TestSSHTargetUsesSSHConfig(t *testing.T) {
	t.Setenv("SAKE_KNOWN_HOSTS_FILE", "")
	if err := os.Unsetenv("SAKE_KNOWN_HOSTS_FILE"); err != nil {
		t.Fatal(err)
	}
	sshConfig := filepath.Join(t.TempDir(), "ssh_config")
	if err := os.WriteFile(sshConfig, []byte("Host web\n  HostName 10.0.0.7\n  User deploy\n  Port 2200\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	config := &dao.Config{SSHConfigFile: &sshConfig, KnownHostsFile: "/config/known_hosts"}

	target, err := sshTarget(dao.Server{Name: "web", Host: "web", User: "samir", Port: 22}, config)
	if err != nil {
		t.Fatal(err)
	}
	args, err := sshArgs(target, config)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-o", "UserKnownHostsFile=/config/known_hosts", "-p", "2200", "deploy@10.0.0.7"}
	if !slices.Equal(args, want) {
		t.Errorf("ssh args are %q, want %q", args, want)
	}
}
