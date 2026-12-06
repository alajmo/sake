package tui

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/rivo/tview"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/run"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
)

// ConfigOptions are the flags the config was read with, which a reload reads it
// with again
type ConfigOptions struct {
	UserConfigPath string
	SSHConfigPath  string
	NoColor        bool
}

func RunTui(config *dao.Config, options ConfigOptions, reload bool) {
	// Expand the servers of inventory scripts, as `sake run` does
	err := config.ParseInventory([]string{})
	core.CheckIfError(err)

	// From here the TUI owns the terminal, so the commands that evaluate
	// $(...) values and inventory scripts don't get it
	core.NoTerminal = true

	app := NewApp(config, options)

	if reload {
		err := WatchFiles(app, config.Path)
		core.CheckIfError(err)
	}

	// Closing the terminal (SIGHUP), or a kill, quits like q does, so a run's
	// local commands are stopped too
	stopSignals := stopOnSignals(app)
	defer stopSignals()

	// Such as a terminal that can't be used
	err = app.Run()

	// Quitting during a run stops its local commands, as Ctrl-C does with
	// `sake run`. The TUI's raw terminal doesn't send them Ctrl-C.
	run.StopLocalCommands()
	core.CheckIfError(err)
}

// exit exits sake, a variable for tests
var exit = os.Exit

// stopOnSignals stops app on a hangup or termination signal, also one that
// comes while it starts. A second one stops the local commands and exits at
// once. It returns a function that stops handling the signals.
//
// An interrupt (SIGINT) is caught and dropped: the TUI's raw terminal doesn't
// send it, so it's Ctrl-C while the TUI is suspended for ssh or the editor,
// which is theirs. (Caught, not ignored, as they'd inherit an ignored signal.)
func stopOnSignals(app *App) (stop func()) {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGTERM, os.Interrupt)
	done := make(chan struct{})

	// next waits for a hangup or termination signal, and is false once stop
	// is called
	next := func() bool {
		for {
			select {
			case sig := <-signals:
				if sig != os.Interrupt {
					return true
				}
			case <-done:
				return false
			}
		}
	}

	go func() {
		if !next() {
			return
		}
		// Queued, so that it stops the app once it runs, if it doesn't yet
		go app.App.QueueUpdate(app.App.Stop)

		if !next() {
			return
		}
		// Give the terminal back (the first stop may be waiting for the event
		// loop), unless that takes too long
		stopped := make(chan struct{})
		go func() {
			app.App.Stop()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(time.Second):
		}
		run.StopLocalCommands()
		exit(1)
	}()

	return func() {
		signal.Stop(signals)
		close(done)
	}
}

type App struct {
	App     *tview.Application
	Path    string
	Options ConfigOptions

	// The pages shown, whose state a reload keeps
	pages *tuiPages

	// Held by a reload from reading the config until the UI shows it, so that
	// reloads (F5, --reload, after editing) apply in turn, each reading the
	// config when its turn comes
	reloadMu sync.Mutex
}

func NewApp(config *dao.Config, options ConfigOptions) *App {
	app := &App{
		App:     tview.NewApplication(),
		Path:    config.Path,
		Options: options,
	}
	// Set once: a run's goroutine and the output's draw timer read it, also
	// during a reload
	misc.App = app.App
	app.setupApp(config)

	return app
}

func (app *App) Run() error {
	return app.App.SetRoot(misc.Pages, true).EnableMouse(true).Run()
}

// readConfig reads the config as at start: with the same flags, and with the
// servers of inventory scripts expanded
func (app *App) readConfig() (dao.Config, error) {
	config, err := dao.ReadConfig(app.Path, app.Options.UserConfigPath, app.Options.SSHConfigPath, app.Options.NoColor)
	if err != nil {
		return config, err
	}
	err = config.ParseInventory([]string{})
	return config, err
}

// Reload reads the config and shows it. It must not run on the event loop,
// as it waits for it.
func (app *App) Reload() {
	app.reloadMu.Lock()
	defer app.reloadMu.Unlock()

	// Read + parse the config off the event loop so disk I/O does not block the UI.
	config, configErr := app.readConfig()
	if configErr != nil {
		// A transient bad save while editing the watched file must not kill the
		// TUI. Surface the parse error and keep the previously loaded config.
		// The error is ANSI-colorized; strip it (a tview TextView renders tview
		// tags, not ANSI) and escape stray brackets so it shows as plain text.
		errText := tview.Escape(core.Strip(configErr.Error()))
		app.App.QueueUpdateDraw(func() {
			components.OpenTextModal("reload-error-modal", errText, "Config Reload Error")
		})
		return
	}

	// tview is single-threaded: all widget mutation (rebuilding misc.Pages,
	// re-registering the input capture, SetRoot) must run on the event loop.
	// QueueUpdateDraw is safe to call from F5's goroutine and the watcher goroutine.
	app.App.QueueUpdateDraw(func() {
		app.rebuild(&config)
	})
}

// rebuild shows config in a new UI, which keeps the page shown, and the
// pages' selections, filters and changed options. Their output is not kept.
func (app *App) rebuild(config *dao.Config) {
	shown, _ := misc.MainPage.GetFrontPage()
	previous := app.pages

	app.setupApp(config)
	app.pages.restore(previous)
	app.App.SetRoot(misc.Pages, true)
	focusPage(shown)
}

func (app *App) setupApp(config *dao.Config) {
	misc.Config = config
	misc.ReloadConfig = app.Reload

	// Load styles
	misc.LoadStyles()
	misc.SetupStyles()

	// Data
	servers := config.Servers
	tasks := config.Tasks
	serverTags := config.GetTags()

	// Create pages
	misc.Pages, app.pages = createPages(servers, serverTags, tasks)

	// Global input handling
	HandleInput(app)
}
