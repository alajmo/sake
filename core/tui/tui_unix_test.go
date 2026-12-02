//go:build !windows

package tui

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/tui/misc"
)

// Closing the terminal (SIGHUP) stops the TUI like q, so that RunTui stops
// the run's local commands
func TestStopOnSignals(t *testing.T) {
	screen := tcell.NewSimulationScreen("")
	app := &App{App: tview.NewApplication().SetScreen(screen).SetRoot(tview.NewBox(), true)}
	t.Cleanup(stopOnSignals(app))

	started := make(chan bool)
	var once sync.Once
	app.App.SetAfterDrawFunc(func(tcell.Screen) { once.Do(func() { close(started) }) })

	done := make(chan error, 1)
	go func() { done <- app.App.Run() }()
	<-started

	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		app.App.Stop()
		t.Fatal("the TUI doesn't stop on SIGHUP")
	}
}

// A signal that comes while the TUI starts stops it once it runs
func TestStopOnSignalsDuringStart(t *testing.T) {
	screen := tcell.NewSimulationScreen("")
	app := &App{App: tview.NewApplication().SetScreen(screen).SetRoot(tview.NewBox(), true)}
	t.Cleanup(stopOnSignals(app))

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// The signal is handled before the TUI runs
	time.Sleep(100 * time.Millisecond)

	done := make(chan error, 1)
	go func() { done <- app.App.Run() }()
	select {
	case err := <-done:
		// Stopping it before it ran would make it start over without its
		// screen, which fails here
		if err != nil {
			t.Errorf("the TUI doesn't run and then stop: %v", err)
		}
	case <-time.After(5 * time.Second):
		app.App.Stop()
		t.Fatal("the TUI doesn't stop for a signal that came while it started")
	}
}

// Reloads apply in turn: a slow reload of an older config doesn't replace a
// newer one
func TestReloadsInTurn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sake.yaml")
	userConfig := filepath.Join(dir, "user-config.yaml")
	write := func(config string) {
		if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tasks:\n  start:\n    cmd: echo start\n")
	if err := os.WriteFile(userConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	app := &App{Path: path, Options: ConfigOptions{UserConfigPath: userConfig}}
	config, err := app.readConfig()
	if err != nil {
		t.Fatal(err)
	}
	app = NewApp(&config, app.Options)
	app.App.SetScreen(tcell.NewSimulationScreen(""))
	started := make(chan bool)
	var once sync.Once
	app.App.SetAfterDrawFunc(func(tcell.Screen) { once.Do(func() { close(started) }) })
	go func() { _ = app.Run() }()
	t.Cleanup(app.App.Stop)
	<-started

	// The first version's inventory script takes a second
	write("servers:\n  inv:\n    inventory: sleep 1; echo 10.0.0.1\ntasks:\n  first:\n    cmd: echo first\n")
	var first sync.WaitGroup
	first.Add(1)
	go func() {
		defer first.Done()
		app.Reload()
	}()

	time.Sleep(200 * time.Millisecond)
	write("tasks:\n  second:\n    cmd: echo second\n")
	app.Reload()
	first.Wait()

	if _, err := misc.Config.GetTask("second"); err != nil {
		t.Errorf("the TUI doesn't show the newest config: %v", err)
	}
}

// An interrupt (Ctrl-C while the TUI is suspended for ssh or the editor)
// doesn't stop the TUI, a hangup does
func TestStopOnSignalsIgnoresInterrupt(t *testing.T) {
	screen := tcell.NewSimulationScreen("")
	app := &App{App: tview.NewApplication().SetScreen(screen).SetRoot(tview.NewBox(), true)}
	t.Cleanup(stopOnSignals(app))

	started := make(chan bool)
	var once sync.Once
	app.App.SetAfterDrawFunc(func(tcell.Screen) { once.Do(func() { close(started) }) })
	done := make(chan error, 1)
	go func() { done <- app.App.Run() }()
	<-started

	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("an interrupt stops the TUI")
	case <-time.After(300 * time.Millisecond):
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		app.App.Stop()
		t.Fatal("a hangup after an interrupt doesn't stop the TUI")
	}
}

// finiScreen is a test screen that records being finalized, which gives the
// terminal back
type finiScreen struct {
	tcell.SimulationScreen
	fini atomic.Bool
}

func (s *finiScreen) Fini() {
	s.fini.Store(true)
	s.SimulationScreen.Fini()
}

// A second signal exits at once, after giving the terminal back, also while
// the event loop is busy
func TestSecondSignalGivesTerminalBack(t *testing.T) {
	screen := &finiScreen{SimulationScreen: tcell.NewSimulationScreen("")}
	app := &App{App: tview.NewApplication().SetScreen(screen).SetRoot(tview.NewBox(), true)}
	t.Cleanup(stopOnSignals(app))

	exited := make(chan bool, 1)
	previous := exit
	exit = func(int) { exited <- screen.fini.Load() }
	t.Cleanup(func() { exit = previous })

	started := make(chan bool)
	var once sync.Once
	app.App.SetAfterDrawFunc(func(tcell.Screen) { once.Do(func() { close(started) }) })
	go func() { _ = app.App.Run() }()
	<-started

	// The event loop is busy, so the first signal's stop waits
	busy := make(chan struct{})
	t.Cleanup(func() { close(busy) })
	go app.App.QueueUpdate(func() { <-busy })

	for range 2 {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	select {
	case gaveBack := <-exited:
		if !gaveBack {
			t.Error("a second signal exits without giving the terminal back")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a second signal doesn't exit")
	}
}
