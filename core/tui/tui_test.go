package tui

import (
	"os"
	"path/filepath"
	"testing"
)

// A reload reads the config with the flags it was read with at start, and
// expands inventory servers
func TestReadConfigUsesOptions(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"sake.yaml": `
servers:
  inv:
    inventory: echo 10.9.0.1
tasks:
  main:
    cmd: echo main
`,
		"user-config.yaml": `
tasks:
  from-user-config:
    cmd: echo user
`,
		"ssh_config": "",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	app := &App{
		Path: filepath.Join(dir, "sake.yaml"),
		Options: ConfigOptions{
			UserConfigPath: filepath.Join(dir, "user-config.yaml"),
			SSHConfigPath:  filepath.Join(dir, "ssh_config"),
		},
	}
	config, err := app.readConfig()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := config.GetTask("from-user-config"); err != nil {
		t.Errorf("config doesn't have the user config's task: %v", err)
	}
	if config.SSHConfigFile == nil || *config.SSHConfigFile != app.Options.SSHConfigPath {
		t.Errorf("SSH config is %v, want %s", config.SSHConfigFile, app.Options.SSHConfigPath)
	}
	if _, err := config.GetServer("inv-0"); err != nil {
		t.Errorf("inventory isn't expanded: %v", err)
	}
}
