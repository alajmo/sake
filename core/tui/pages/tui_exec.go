package pages

import (
	"fmt"
	"sync/atomic"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/run"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
	"github.com/alajmo/sake/core/tui/views"
)

type TExecPage struct {
	Root *tview.Flex

	focusable   []*misc.TItem
	serverData  *views.TServer
	commandArea *tview.TextArea
	outputView  *components.TOutput
	spec        *views.TSpec
	// Set while a run is going on, shared with the page after a reload
	running *atomic.Bool
	// Cancels the run going on (Ctrl-G), shared like running
	canceler *run.Canceler
}

func CreateExecPage(
	servers []dao.Server,
	serverTags []string,
) *TExecPage {
	e := &TExecPage{running: new(atomic.Bool)}

	// Data. The panes are numbered in focus order: command, output,
	// servers and tags.
	e.serverData = views.CreateServersData(
		servers,
		serverTags,
		[]string{"Server", "Host", "Tags"},
		3,
		true,
		true,
		true,
		len(serverTags) > 0,
	)

	// Command input area
	e.commandArea = tview.NewTextArea()
	e.commandArea.SetBorder(true)
	e.commandArea.SetTitle(misc.Escape(" [1] Command "))
	e.commandArea.SetTitleAlign(tview.AlignLeft)
	e.commandArea.SetBorderColor(misc.STYLE_BORDER.Fg)
	e.commandArea.SetPlaceholder("Enter command to execute...")

	// Output view
	e.outputView = &components.TOutput{Title: "[2] Output"}
	e.outputView.Create()

	// Spec options
	e.spec = views.CreateSpecView()

	// Shortcut info view
	execInfoView := views.CreateExecInfoView()

	// Left panel: Command input + Output
	leftPanel := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(e.commandArea, 5, 0, true).
		AddItem(e.outputView.Root, 0, 1, false)

	// Right panel: Servers with table/tree toggle
	isServerTable := e.serverData.ServerStyle == "server-table"
	serverPages := tview.NewPages().
		AddPage("server-table", tview.NewFlex().SetDirection(tview.FlexRow).AddItem(e.serverData.ServerTableView.Root, 0, 1, true), true, isServerTable).
		AddPage("server-tree", tview.NewFlex().SetDirection(tview.FlexRow).AddItem(e.serverData.ServerTreeView.Root, 0, 1, false), true, !isServerTable)

	serverViewPane := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(serverPages, 0, 1, true)

	// Handle Ctrl+E for server view toggle
	serverViewPane.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if misc.IsTyping() {
			return event
		}

		switch event.Key() {
		case tcell.KeyCtrlE:
			if e.serverData.ServerStyle == "server-table" {
				e.serverData.ServerStyle = "server-tree"
			} else {
				e.serverData.ServerStyle = "server-table"
			}
			serverPages.SwitchToPage(e.serverData.ServerStyle)
			e.focusable = e.updateExecFocusable()
			// Find the server view in focusable and focus it
			for _, item := range e.focusable {
				if item.Primitive == e.serverData.ServerTableView.Table ||
					item.Primitive == e.serverData.ServerTreeView.Tree {
					misc.App.SetFocus(item.Primitive)
					misc.ExecLastFocus = &item.Primitive
					break
				}
			}
			return nil
		}
		return event
	})

	rightPanel := tview.NewFlex().
		SetDirection(tview.FlexColumn).
		AddItem(serverViewPane, 0, 1, true)

	if e.serverData.TagView != nil && len(serverTags) > 0 {
		rightPanel.AddItem(e.serverData.TagView.Root, 20, 0, false)
	}

	// Main layout
	mainLayout := tview.NewFlex().
		SetDirection(tview.FlexColumn).
		AddItem(leftPanel, 0, 1, true).
		AddItem(rightPanel, 0, 1, false)

	// This page's own search input (registered so SwitchToPage can activate it).
	search := components.CreateSearch()
	misc.PageSearch["exec"] = search

	// Page with info at bottom
	page := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(mainLayout, 0, 1, true).
		AddItem(execInfoView, 1, 0, false).
		AddItem(search, 1, 0, false)

	// Focus
	e.focusable = e.updateExecFocusable()
	misc.ExecLastFocus = &e.focusable[0].Primitive

	// Focus handlers for command area
	e.commandArea.SetFocusFunc(func() {
		misc.PreviousPane = e.commandArea
		e.commandArea.SetBorderColor(misc.STYLE_BORDER_FOCUS.Fg)
	})
	e.commandArea.SetBlurFunc(func() {
		e.commandArea.SetBorderColor(misc.STYLE_BORDER.Fg)
	})

	// Shortcuts
	page.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyCtrlR:
			// Ignore the keypress entirely while a run is in flight.
			if e.running.Load() {
				return nil
			}
			e.execCommand()
			return nil
		case tcell.KeyCtrlO:
			e.spec.ShowSpec(views.DefaultSpec())
			components.OpenModal("spec-modal", "Options", e.spec.View, 35, 14)
			return nil
		case tcell.KeyTab:
			nextPrimitive := misc.FocusNext(e.focusable)
			misc.ExecLastFocus = nextPrimitive
			return nil
		case tcell.KeyBacktab:
			nextPrimitive := misc.FocusPrevious(e.focusable)
			misc.ExecLastFocus = nextPrimitive
			return nil
		case tcell.KeyCtrlG:
			cancelRun(e.running, e.canceler, e.outputView)
			return nil
		case tcell.KeyCtrlX:
			// In the command area, Ctrl-X cuts the selected text
			if misc.App.GetFocus() == e.commandArea {
				return event
			}
			e.outputView.Clear()
			return nil
		case tcell.KeyRune:
			// Allow typing in the command area and filters
			if misc.IsTyping() {
				return event
			}
			switch event.Rune() {
			case 'd': // Toggle describe modal
				if components.CloseDescribeModal() {
					return nil
				}
				e.describeServer()
				return nil
			case 'C': // Clear filters
				e.serverData.Emitter.PublishAndWait(misc.Event{Name: "remove_tag_filter", Data: ""})
				e.serverData.Emitter.PublishAndWait(misc.Event{Name: "remove_tag_selections", Data: ""})
				e.serverData.Emitter.PublishAndWait(misc.Event{Name: "remove_server_filter", Data: ""})
				e.serverData.Emitter.PublishAndWait(misc.Event{Name: "remove_server_selections", Data: ""})
				e.serverData.Emitter.Publish(misc.Event{Name: "filter_servers", Data: ""})
				return nil
			case '1', '2', '3', '4', '5', '6', '7', '8', '9':
				if next := misc.FocusPage(event, e.focusable); next != nil {
					misc.ExecLastFocus = next
				}
				return nil
			}
		}

		return event
	})

	e.Root = page
	return e
}

func (e *TExecPage) updateExecFocusable() []*misc.TItem {
	focusable := []*misc.TItem{
		misc.GetTUIItem(e.commandArea, e.commandArea.Box),
		misc.GetTUIItem(e.outputView.Output, e.outputView.Output.Box),
	}

	// Add server view based on current style
	if e.serverData.ServerStyle == "server-table" {
		focusable = append(focusable, misc.GetTUIItem(
			e.serverData.ServerTableView.Table,
			e.serverData.ServerTableView.Table.Box,
		))
	} else {
		focusable = append(focusable, misc.GetTUIItem(
			e.serverData.ServerTreeView.Tree,
			e.serverData.ServerTreeView.Tree.Box,
		))
	}

	if e.serverData.TagView != nil && len(e.serverData.ServerTags) > 0 {
		focusable = append(
			focusable,
			misc.GetTUIItem(
				e.serverData.TagView.List,
				e.serverData.TagView.List.Box,
			),
		)
	}

	return focusable
}

// Restore keeps the state of old, this page before a reload: the command,
// selections, filters and changed options
func (e *TExecPage) Restore(old *TExecPage) {
	// A run that's still going on blocks Ctrl-R on this page too
	e.running = old.running
	e.canceler = old.canceler
	if e.running.Load() {
		e.outputView.Write(runFromBeforeReload)
	}
	e.commandArea.SetText(old.commandArea.GetText(), true)
	e.serverData.Restore(old.serverData)
	e.spec.Restore(old.spec)
}

func (e *TExecPage) execCommand() {
	// Get command
	command := e.commandArea.GetText()
	if command == "" {
		e.outputView.Write("[yellow]No command entered[-]\n")
		return
	}

	// Get selected servers
	selectedServers := e.serverData.GetSelectedServerObjects()
	if len(selectedServers) == 0 {
		e.outputView.Write("[yellow]No servers selected[-]\n")
		return
	}

	// Re-entrancy guard: ignore overlapping runs (CAS fails if one is already
	// in flight). Released when the run goroutine finishes.
	if !e.running.CompareAndSwap(false, true) {
		return
	}

	// Clear output if option is set, and follow the run's output
	if e.spec.ClearBeforeRun {
		e.outputView.Clear()
	}
	e.outputView.FollowEnd()

	// Get writer for output
	writer := e.outputView.GetWriter()

	// Snapshot the spec on the event loop so the options modal toggling its
	// fields mid-run cannot race with the run goroutine reading them. The same
	// for the config, which a reload replaces.
	specSnapshot := *e.spec
	config := misc.Config
	task := commandTask(command)
	canceler := run.NewCanceler()
	e.canceler = canceler

	// Run command, its errors are shown in the output
	go func() {
		defer e.running.Store(false)
		_ = runInView(config, canceler, task, selectedServers, writer, specSnapshot)
		if canceler.Canceled() {
			_, _ = fmt.Fprintf(writer, "[yellow]Canceled[-]\n")
		}
		misc.App.QueueUpdateDraw(func() {})
	}()
}

func (e *TExecPage) describeServer() {
	var serverName string

	if e.serverData.ServerStyle == "server-table" {
		// Get currently focused server from table
		row, _ := e.serverData.ServerTableView.Table.GetSelection()
		if row < 1 {
			return
		}

		servers := e.serverData.GetFilteredServers()
		if row-1 >= len(servers) {
			return
		}
		serverName = servers[row-1].Name
	} else {
		// Get currently focused server from tree
		node := e.serverData.ServerTreeView.Tree.GetCurrentNode()
		if node == nil {
			return
		}
		ref := node.GetReference()
		if ref == nil {
			return
		}
		serverName = ref.(string)
		if serverName == "" {
			return
		}
	}

	// Get full server from config for complete info
	fullServer, err := misc.Config.GetServer(serverName)
	if err != nil {
		return
	}

	// Get bastion hosts as strings
	var bastions []string
	for _, bastion := range fullServer.Bastions {
		bastionStr := bastion.Host
		if bastion.User != "" {
			bastionStr = bastion.User + "@" + bastionStr
		}
		bastions = append(bastions, bastionStr)
	}

	// Get identity file
	identityFile := ""
	if fullServer.IdentityFile != nil {
		identityFile = *fullServer.IdentityFile
	}

	description := misc.FormatServerBlock(
		fullServer.Name,
		fullServer.Desc,
		fullServer.Host,
		fullServer.User,
		fullServer.Port,
		fullServer.Local,
		fullServer.Tags,
		bastions,
		identityFile,
		fullServer.LocalDir,
		fullServer.RemoteDir,
		fullServer.GetValue("become", 0),
		fullServer.BecomeUser,
	)
	components.OpenTextModal("describe-modal", description, fullServer.Name)
}

// commandTask returns the task that runs command, read on the event loop
func commandTask(command string) *dao.Task {
	return &dao.Task{
		Name: "exec",
		Tasks: []dao.TaskCmd{
			{
				Name: "exec",
				Cmd:  command,
			},
		},
		// The spec and theme `sake exec` uses
		Spec:  views.DefaultSpec(),
		Theme: views.DefaultTheme(),
	}
}
