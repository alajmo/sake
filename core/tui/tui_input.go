package tui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
	"github.com/alajmo/sake/core/tui/views"
)

func HandleInput(app *App) {
	var lastSearchQuery string
	var lastFoundRow, lastFoundCol int
	searchDirection := 1

	misc.App.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		currentFocus := misc.App.GetFocus()

		// Modal handling takes precedence over the global nav/reload keys below.
		// Otherwise F1-F4 would switch the page and move focus behind the still
		// drawn (fullscreen) modal, and F5 would rebuild the whole UI out from
		// under it.
		if components.IsModalOpen() {
			switch event.Key() {
			case tcell.KeyEscape:
				components.CloseModal()
				return nil
			case tcell.KeyRune:
				switch event.Rune() {
				case 'q':
					// Close the front modal (like Escape) rather than quitting the
					// app, so a stray 'q' while navigating a form modal (e.g. the
					// Ctrl-o options modal) doesn't kill the TUI.
					components.CloseModal()
					return nil
				case 'd':
					// Close describe modal with 'd' key
					if components.CloseDescribeModal() {
						return nil
					}
				}
			}
			return event
		}

		// Global nav / reload keys
		switch event.Key() {
		case tcell.KeyF1:
			SwitchToPage("run")
			misc.App.SetFocus(*misc.RunLastFocus)
			return nil
		case tcell.KeyF2:
			SwitchToPage("exec")
			misc.App.SetFocus(*misc.ExecLastFocus)
			return nil
		case tcell.KeyF3:
			SwitchToPage("servers")
			misc.App.SetFocus(*misc.ServersLastFocus)
			return nil
		case tcell.KeyF4:
			SwitchToPage("tasks")
			misc.App.SetFocus(*misc.TasksLastFocus)
			return nil
		case tcell.KeyF5:
			go app.Reload()
			return nil
		case tcell.KeyF6:
			misc.App.Sync()
			return nil
		}

		// Search
		if currentFocus == misc.Search {
			lastFoundRow, lastFoundCol = -1, -1
			switch event.Key() {
			case tcell.KeyEscape:
				components.EmptySearch()
				misc.FocusPreviousPage()
				return nil
			case tcell.KeyEnter:
				return handleSearchInput(event, searchDirection, &lastFoundRow, &lastFoundCol)
			}
			return event
		}

		// Input
		if _, ok := currentFocus.(*tview.InputField); ok {
			return event
		}
		// TextArea
		if _, ok := currentFocus.(*tview.TextArea); ok {
			return event
		}

		// Main
		switch event.Key() {
		case tcell.KeyEscape:
			components.EmptySearch()
			return nil
		case tcell.KeyRune:
			switch event.Rune() {
			case 'q':
				misc.App.Stop()
				return nil
			case 'R':
				misc.App.Sync()
				return nil
			case 's':
				SwitchToPage("servers")
				misc.App.SetFocus(*misc.ServersLastFocus)
				return nil
			case 't':
				SwitchToPage("tasks")
				misc.App.SetFocus(*misc.TasksLastFocus)
				return nil
			case 'r':
				SwitchToPage("run")
				misc.App.SetFocus(*misc.RunLastFocus)
				return nil
			case 'e':
				SwitchToPage("exec")
				misc.App.SetFocus(*misc.ExecLastFocus)
				return nil
			case '?':
				views.ShowHelpModal()
				return nil
			case '/':
				components.ShowSearch()
				return nil
			case 'n':
				searchDirection = 1
				return handleSearchInput(event, searchDirection, &lastFoundRow, &lastFoundCol)
			case 'N':
				searchDirection = -1
				return handleSearchInput(event, searchDirection, &lastFoundRow, &lastFoundCol)
			}
		}

		return event
	})

	// Each page owns its own search input, but they all drive the same search
	// state and act on whichever content pane is currently focused
	// (misc.PreviousPane), so wire the same handler onto all of them.
	searchChanged := func(query string) {
		if query != lastSearchQuery {
			lastSearchQuery = query
			lastFoundRow, lastFoundCol = -1, -1
			searchDirection = 1

			switch prevPage := misc.PreviousPane.(type) {
			case *tview.Table:
				components.SearchInTable(prevPage, query, &lastFoundRow, &lastFoundCol, searchDirection)
			case *tview.List:
				components.SearchInList(prevPage, query, &lastFoundRow, searchDirection)
			case *tview.TreeView:
				components.SearchInTree(prevPage, query, &lastFoundRow, searchDirection)
			}
		}
	}
	for _, search := range misc.PageSearch {
		search.SetChangedFunc(searchChanged)
	}
}

func handleSearchInput(_ *tcell.EventKey, searchDirection int, lastFoundRow *int, lastFoundCol *int) *tcell.EventKey {
	query := misc.Search.GetText()
	if query == "" {
		return nil
	}

	switch prevPage := misc.PreviousPane.(type) {
	case *tview.Table:
		misc.App.SetFocus(prevPage)
		components.SearchInTable(prevPage, query, lastFoundRow, lastFoundCol, searchDirection)
	case *tview.List:
		misc.App.SetFocus(prevPage)
		components.SearchInList(prevPage, query, lastFoundRow, searchDirection)
	case *tview.TreeView:
		misc.App.SetFocus(prevPage)
		components.SearchInTree(prevPage, query, lastFoundRow, searchDirection)
	}

	return nil
}
