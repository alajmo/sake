//go:build !windows

package tui

import (
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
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
