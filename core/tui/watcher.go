package tui

import (
	"fmt"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/alajmo/sake/core/tui/components"
)

// reloadDebounce collapses the burst of fsnotify Write events that a single
// file save typically emits into one reload.
const reloadDebounce = 100 * time.Millisecond

// WatchFiles reloads app when one of paths is written. It's called before the
// TUI starts, so it returns setup errors; later errors are shown in the TUI,
// which owns the terminal.
func WatchFiles(app *App, paths ...string) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	for _, path := range paths {
		if err := watcher.Add(path); err != nil {
			_ = watcher.Close()
			return err
		}
	}

	go func() {
		defer func() { _ = watcher.Close() }()
		var debounce *time.Timer
		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if event.Has(fsnotify.Write) {
					// Reset the timer on every write so rapid bursts collapse
					// into a single Reload once writes settle. Reload itself
					// marshals onto the event loop via QueueUpdateDraw.
					if debounce != nil {
						debounce.Stop()
					}
					debounce = time.AfterFunc(reloadDebounce, app.Reload)
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				app.App.QueueUpdateDraw(func() {
					components.OpenErrorModal("watch-error-modal", fmt.Errorf("watching the config for changes: %w", err), "Reload Error")
				})
			}
		}
	}()

	return nil
}
