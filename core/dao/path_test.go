package dao

import (
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestExpandPath(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	t.Setenv("KEYS", "/keys")

	tests := []struct {
		path string
		want string
	}{
		{"$KEYS/deploy", "/keys/deploy"},
		{"${KEYS}/deploy", "/keys/deploy"},
		{"$HOME/.ssh/id", "/home/me/.ssh/id"},
		{"~/.ssh/id", "/home/me/.ssh/id"},
		{"~", "/home/me"},
		{"/abs/id", "/abs/id"},
		{"keys/id", "/project/keys/id"},
		{"~user/id", "/project/~user/id"},
	}
	for _, tt := range tests {
		got, err := expandPath(tt.path, "/project")
		if err != nil {
			t.Errorf("expandPath(%q) returned %v", tt.path, err)
		} else if got != tt.want {
			t.Errorf("expandPath(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

// parseTestConfig parses the config in content, saved as sake.yaml in a new
// folder
func parseTestConfig(t *testing.T, content string) (Config, error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "sake.yaml")
	writeFile(t, path, content)

	c := ConfigYAML{Path: path, Dir: dir}
	if err := yaml.Unmarshal([]byte(content), &c); err != nil {
		t.Fatal(err)
	}
	return c.parseConfig()
}

func TestIdentityFileExpandsEnv(t *testing.T) {
	keys := t.TempDir()
	writeFile(t, filepath.Join(keys, "deploy"), "")
	t.Setenv("KEYS", keys)

	config, err := parseTestConfig(t, `servers:
  web:
    host: 10.0.0.1
    user: test
    identity_file: $KEYS/deploy
`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := *config.Servers[0].IdentityFile, filepath.Join(keys, "deploy"); got != want {
		t.Errorf("identity_file = %q, want %q", got, want)
	}
}

// With $HOME unset, `~` comes from the user database instead of panicking
func TestTildePathsWithoutHOME(t *testing.T) {
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		t.Skip("no user database entry")
	}
	t.Setenv("HOME", "")

	config, err := parseTestConfig(t, `known_hosts_file: ~/kh
`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := config.KnownHostsFile, filepath.Join(u.HomeDir, "kh"); got != want {
		t.Errorf("known_hosts_file = %q, want %q", got, want)
	}

	// The key doesn't exist, so the error names the path it expanded to
	missing := filepath.Join(u.HomeDir, ".ssh", "sake-test-missing-key")
	_, err = parseTestConfig(t, `servers:
  web:
    host: 10.0.0.1
    user: test
    identity_file: ~/.ssh/sake-test-missing-key
`)
	if err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("parsing identity_file ~/.ssh/sake-test-missing-key returned %v, want an error for %s", err, missing)
	}
}
