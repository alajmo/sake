package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
)

// A reload of a config that can't be read shows why, and keeps the config the
// TUI has, instead of stopping it. A config that can be read is shown after it.
func TestReloadKeepsConfigOnError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sake.yaml")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"user-config.yaml", "ssh_config"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("servers:\n  a:\n    host: 10.0.0.1\ntasks:\n  hello:\n    cmd: echo hello\n")

	app := &App{Path: path, Options: ConfigOptions{
		UserConfigPath: filepath.Join(dir, "user-config.yaml"),
		SSHConfigPath:  filepath.Join(dir, "ssh_config"),
	}}
	config, err := app.readConfig()
	if err != nil {
		t.Fatal(err)
	}
	app = NewApp(&config, app.Options)

	// Reloads draw on the event loop, which runs on a screen
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	misc.App.SetScreen(screen)
	done := make(chan error, 1)
	go func() { done <- app.Run() }()
	t.Cleanup(func() {
		misc.App.Stop()
		<-done
	})

	// reload reloads, and waits for the UI to show its result
	reload := func(content string, wantModal bool) {
		t.Helper()
		write(content)
		app.Reload()
		deadline := time.Now().Add(5 * time.Second)
		for {
			shown := make(chan bool, 1)
			misc.App.QueueUpdate(func() { shown <- components.IsModalOpen() })
			if <-shown == wantModal {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("modal open is %v, want %v", !wantModal, wantModal)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	counts := func() (servers, tasks int) {
		result := make(chan [2]int, 1)
		misc.App.QueueUpdate(func() { result <- [2]int{len(misc.Config.Servers), len(misc.Config.Tasks)} })
		got := <-result
		return got[0], got[1]
	}
	closeModal := func() {
		done := make(chan struct{})
		misc.App.QueueUpdate(func() { components.CloseModal(); close(done) })
		<-done
	}

	for _, c := range []struct{ name, content string }{
		{"invalid yaml", "servers: [\n"},
		{"missing import", "import: [nope.yaml]\n"},
		{"failing inventory", "servers:\n  inv:\n    inventory: exit 1\n"},
	} {
		reload(c.content, true)
		if servers, tasks := counts(); servers != 1 || tasks != 1 {
			t.Errorf("%s: the config has %d servers and %d tasks after the reload, want 1 and 1", c.name, servers, tasks)
		}
		closeModal()
	}

	reload("servers:\n  a:\n    host: 10.0.0.1\n  b:\n    host: 10.0.0.2\n", false)
	if servers, tasks := counts(); servers != 2 || tasks != 0 {
		t.Errorf("the config has %d servers and %d tasks after a good reload, want 2 and 0", servers, tasks)
	}
}
