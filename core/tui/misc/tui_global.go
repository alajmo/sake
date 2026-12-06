package misc

import (
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
)

var Config *dao.Config

var App *tview.Application
var Pages *tview.Pages
var MainPage *tview.Pages
var PreviousPane tview.Primitive

// ReloadConfig re-reads the config from disk and rebuilds the UI on the event
// loop. The top-level tui package wires this up at startup so lower-level
// packages (e.g. views) can trigger the reload path without importing tui,
// which would create an import cycle.
var ReloadConfig func()

// Nav buttons
var ServerBtn *tview.Button
var TaskBtn *tview.Button
var RunBtn *tview.Button
var ExecBtn *tview.Button
var HelpBtn *tview.Button
var OverviewBtn *tview.Button

// Last focus per page
var ServersLastFocus *tview.Primitive
var TasksLastFocus *tview.Primitive
var RunLastFocus *tview.Primitive
var ExecLastFocus *tview.Primitive

// Misc
var HelpModal *tview.Modal

// Search points at the active page's search input. The global search logic
// (input handler, ShowSearch/EmptySearch) operates through this single handle.
var Search *tview.InputField

// PageSearch holds each page's own search input, keyed by page name. A single
// shared input added to all four page Flexes shares one rect/focus and is
// fragile tview usage; each page now embeds its own input and SwitchToPage
// repoints Search at the active page's input.
var PageSearch = map[string]*tview.InputField{}
