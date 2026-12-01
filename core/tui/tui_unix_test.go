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
	stopOnSignals(app)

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
