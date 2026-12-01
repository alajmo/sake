package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/tui/misc"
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

// A reload shows the page that was shown, with its focus
func TestRebuildKeepsPage(t *testing.T) {
	dir := t.TempDir()
	config := "servers:\n  local:\n    host: localhost\n    local: true\ntasks:\n  hello:\n    cmd: echo hello\n"
	if err := os.WriteFile(filepath.Join(dir, "sake.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "user-config.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{Path: filepath.Join(dir, "sake.yaml"), Options: ConfigOptions{UserConfigPath: filepath.Join(dir, "user-config.yaml")}}
	read, err := app.readConfig()
	if err != nil {
		t.Fatal(err)
	}

	app = NewApp(&read, app.Options)
	focusPage("servers")
	app.rebuild(&read)

	if page, _ := misc.MainPage.GetFrontPage(); page != "servers" {
		t.Errorf("page %s is shown after a reload, want servers", page)
	}
	if misc.App.GetFocus() != *misc.ServersLastFocus {
		t.Error("the servers page doesn't have the focus after a reload")
	}
}

// A file that can't be watched is an error for sake tui --reload to show,
// before the TUI starts
func TestWatchFilesError(t *testing.T) {
	app := &App{App: tview.NewApplication()}
	if err := WatchFiles(app, filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("watching a missing file gives no error")
	}
}

// A reload doesn't write misc.App, which a run's goroutine reads (go test -race
// reports it)
func TestRebuildKeepsAppForRuns(t *testing.T) {
	dir := t.TempDir()
	config := "servers:\n  local:\n    host: localhost\n    local: true\ntasks:\n  hello:\n    cmd: echo hello\n"
	if err := os.WriteFile(filepath.Join(dir, "sake.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "user-config.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{Path: filepath.Join(dir, "sake.yaml"), Options: ConfigOptions{UserConfigPath: filepath.Join(dir, "user-config.yaml")}}
	read, err := app.readConfig()
	if err != nil {
		t.Fatal(err)
	}
	app = NewApp(&read, app.Options)

	// Like a run's goroutine
	done := make(chan bool)
	go func() {
		defer close(done)
		for range 100 {
			if misc.App != app.App {
				t.Error("misc.App isn't the app")
				return
			}
		}
	}()
	app.rebuild(&read)
	<-done
}
