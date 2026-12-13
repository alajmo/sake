package pages

import (
	"sync/atomic"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/run"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
	"github.com/alajmo/sake/core/tui/views"
)

type TRunPage struct {
	Root *tview.Flex

	focusable  []*misc.TItem
	taskData   *views.TTask
	serverData *views.TServer
	outputView *components.TOutput
	spec       *views.TSpec
	// Set while a run is going on, shared with the page after a reload
	running *atomic.Bool
	// Cancels the run going on (Ctrl-G), shared like running
	canceler *run.Canceler
}

func CreateRunPage(
	tasks []dao.Task,
	servers []dao.Server,
	serverTags []string,
) *TRunPage {
	r := &TRunPage{running: new(atomic.Bool)}

	// Data
	r.taskData = views.CreateTasksData(
		tasks,
		[]string{"Task", "Name", "Description"},
		1,
		true,
		true,
		true,
	)

	r.serverData = views.CreateServersData(
		servers,
		serverTags,
		[]string{"Server", "Host", "Tags"},
		2,
		true,
		true,
		true,
		len(serverTags) > 0,
	)

	// Views
	r.outputView = &components.TOutput{Title: "Output"}
	r.outputView.Create()

	// Spec options
	r.spec = views.CreateSpecView()

	// Shortcut info views
	runInfoView := views.CreateRunInfoView()
	execInfoView := views.CreateExecInfoView()

	// Selection page (tasks and servers)
	selectionPage := r.createSelectionPage(runInfoView)

	// Output page with info
	outputPage := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(r.outputView.Root, 0, 1, true).
		AddItem(execInfoView, 1, 0, false)

	// Pages container
	pages := tview.NewPages().
		AddPage("run-selection", selectionPage, true, true).
		AddPage("run-output", outputPage, true, false)

	// This page's own search input (registered so SwitchToPage can activate it).
	search := components.CreateSearch()
	misc.PageSearch["run"] = search

	// Main page
	page := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(pages, 0, 1, true).
		AddItem(search, 1, 0, false)

	// Focus
	r.focusable = r.updateSelectionFocusable()
	misc.RunLastFocus = &r.focusable[0].Primitive

	// Shortcuts
	page.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyCtrlS:
			r.focusable = r.switchView(pages)
			misc.App.SetFocus(r.focusable[0].Primitive)
			misc.RunLastFocus = &r.focusable[0].Primitive
			return nil
		case tcell.KeyCtrlR:
			r.focusable = r.switchBeforeRun(pages)
			misc.App.SetFocus(r.focusable[0].Primitive)
			misc.RunLastFocus = &r.focusable[0].Primitive
			// While a run is going on, the output shows it, or says it's from
			// before a reload
			if r.running.Load() {
				return nil
			}
			r.runTasks()
			return nil
		case tcell.KeyTab:
			nextPrimitive := misc.FocusNext(r.focusable)
			misc.RunLastFocus = nextPrimitive
			return nil
		case tcell.KeyBacktab:
			nextPrimitive := misc.FocusPrevious(r.focusable)
			misc.RunLastFocus = nextPrimitive
			return nil
		case tcell.KeyCtrlO:
			r.spec.ShowSpec(r.optionsSpec())
			components.OpenModal("spec-modal", "Options", r.spec.View, 35, 14)
			return nil
		case tcell.KeyCtrlG:
			cancelRun(r.running, r.canceler, r.outputView)
			return nil
		case tcell.KeyCtrlX:
			r.outputView.Clear()
			return nil
		case tcell.KeyRune:
			if misc.IsTyping() {
				return event
			}
			name, _ := pages.GetFrontPage()
			if name == "run-selection" {
				switch event.Rune() {
				case 'd': // Toggle describe modal
					if components.CloseDescribeModal() {
						return nil
					}
					r.describeItem()
					return nil
				case 'C': // Clear filters
					r.serverData.Emitter.PublishAndWait(misc.Event{Name: "remove_tag_filter", Data: ""})
					r.serverData.Emitter.PublishAndWait(misc.Event{Name: "remove_tag_selections", Data: ""})
					r.serverData.Emitter.PublishAndWait(misc.Event{Name: "remove_server_filter", Data: ""})
					r.serverData.Emitter.PublishAndWait(misc.Event{Name: "remove_server_selections", Data: ""})
					r.serverData.Emitter.Publish(misc.Event{Name: "filter_servers", Data: ""})

					r.taskData.Emitter.PublishAndWait(misc.Event{Name: "remove_task_filter", Data: ""})
					r.taskData.Emitter.PublishAndWait(misc.Event{Name: "remove_task_selections", Data: ""})
					r.taskData.Emitter.Publish(misc.Event{Name: "filter_tasks", Data: ""})
					return nil
				case '1', '2', '3', '4', '5', '6', '7', '8', '9':
					if next := misc.FocusPage(event, r.focusable); next != nil {
						misc.RunLastFocus = next
					}
					return nil
				}
			}
		}

		return event
	})

	r.Root = page
	return r
}

func (r *TRunPage) createSelectionPage(info *tview.TextView) *tview.Flex {
	// Left: Tasks with table/tree toggle
	isTaskTable := r.taskData.TaskStyle == "task-table"
	taskPages := tview.NewPages().
		AddPage("task-table", tview.NewFlex().SetDirection(tview.FlexRow).AddItem(r.taskData.TaskTableView.Root, 0, 1, true), true, isTaskTable).
		AddPage("task-tree", tview.NewFlex().SetDirection(tview.FlexRow).AddItem(r.taskData.TaskTreeView.Root, 0, 1, false), true, !isTaskTable)

	taskPane := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(taskPages, 0, 1, true)

	// Handle Ctrl+E for task view toggle
	taskPane.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if misc.IsTyping() {
			return event
		}

		switch event.Key() {
		case tcell.KeyCtrlE:
			if r.taskData.TaskStyle == "task-table" {
				r.taskData.TaskStyle = "task-tree"
			} else {
				r.taskData.TaskStyle = "task-table"
			}
			taskPages.SwitchToPage(r.taskData.TaskStyle)
			r.focusable = r.updateSelectionFocusable()
			misc.App.SetFocus(r.focusable[0].Primitive)
			misc.RunLastFocus = &r.focusable[0].Primitive
			return nil
		}
		return event
	})

	// Right: Servers with table/tree toggle
	isServerTable := r.serverData.ServerStyle == "server-table"
	serverPages := tview.NewPages().
		AddPage("server-table", tview.NewFlex().SetDirection(tview.FlexRow).AddItem(r.serverData.ServerTableView.Root, 0, 1, true), true, isServerTable).
		AddPage("server-tree", tview.NewFlex().SetDirection(tview.FlexRow).AddItem(r.serverData.ServerTreeView.Root, 0, 1, false), true, !isServerTable)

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
			if r.serverData.ServerStyle == "server-table" {
				r.serverData.ServerStyle = "server-tree"
			} else {
				r.serverData.ServerStyle = "server-table"
			}
			serverPages.SwitchToPage(r.serverData.ServerStyle)
			r.focusable = r.updateSelectionFocusable()
			// Find the server view in focusable and focus it
			for _, item := range r.focusable {
				if item.Primitive == r.serverData.ServerTableView.Table ||
					item.Primitive == r.serverData.ServerTreeView.Tree {
					misc.App.SetFocus(item.Primitive)
					misc.RunLastFocus = &item.Primitive
					break
				}
			}
			return nil
		}
		return event
	})

	serverPane := tview.NewFlex().
		SetDirection(tview.FlexColumn).
		AddItem(serverViewPane, 0, 1, true)

	if r.serverData.TagView != nil && len(r.serverData.ServerTags) > 0 {
		serverPane.AddItem(r.serverData.TagView.Root, 20, 0, false)
	}

	// Main layout
	mainContent := tview.NewFlex().
		SetDirection(tview.FlexColumn).
		AddItem(taskPane, 0, 1, true).
		AddItem(serverPane, 0, 1, false)

	// Page with info at bottom
	page := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(mainContent, 0, 1, true).
		AddItem(info, 1, 0, false)

	return page
}

func (r *TRunPage) updateSelectionFocusable() []*misc.TItem {
	var focusable []*misc.TItem

	// Add task view based on current style
	if r.taskData.TaskStyle == "task-table" {
		focusable = append(focusable, misc.GetTUIItem(
			r.taskData.TaskTableView.Table,
			r.taskData.TaskTableView.Table.Box,
		))
	} else {
		focusable = append(focusable, misc.GetTUIItem(
			r.taskData.TaskTreeView.Tree,
			r.taskData.TaskTreeView.Tree.Box,
		))
	}

	// Add server view based on current style
	if r.serverData.ServerStyle == "server-table" {
		focusable = append(focusable, misc.GetTUIItem(
			r.serverData.ServerTableView.Table,
			r.serverData.ServerTableView.Table.Box,
		))
	} else {
		focusable = append(focusable, misc.GetTUIItem(
			r.serverData.ServerTreeView.Tree,
			r.serverData.ServerTreeView.Tree.Box,
		))
	}

	if r.serverData.TagView != nil && len(r.serverData.ServerTags) > 0 {
		focusable = append(
			focusable,
			misc.GetTUIItem(
				r.serverData.TagView.List,
				r.serverData.TagView.List.Box,
			),
		)
	}

	return focusable
}

func (r *TRunPage) updateOutputFocusable() []*misc.TItem {
	return []*misc.TItem{
		misc.GetTUIItem(r.outputView.Output, r.outputView.Output.Box),
	}
}

func (r *TRunPage) switchView(pages *tview.Pages) []*misc.TItem {
	name, _ := pages.GetFrontPage()
	if name == "run-output" {
		pages.SwitchToPage("run-selection")
		return r.updateSelectionFocusable()
	}
	pages.SwitchToPage("run-output")
	return r.updateOutputFocusable()
}

func (r *TRunPage) switchBeforeRun(pages *tview.Pages) []*misc.TItem {
	name, _ := pages.GetFrontPage()
	if name == "run-selection" {
		pages.SwitchToPage("run-output")
		return r.updateOutputFocusable()
	}
	return r.focusable
}

func (r *TRunPage) runTasks() {
	// Get selected servers
	selectedServers := r.serverData.GetSelectedServerObjects()
	if len(selectedServers) == 0 {
		r.outputView.Write("[yellow]No servers selected[-]\n")
		return
	}

	// Get selected tasks
	selectedTasks := r.taskData.GetSelectedTaskObjects()
	if len(selectedTasks) == 0 {
		r.outputView.Write("[yellow]No tasks selected[-]\n")
		return
	}

	// Re-entrancy guard: ignore overlapping runs (CAS fails if one is already
	// in flight). Released when the run goroutine finishes.
	if !r.running.CompareAndSwap(false, true) {
		return
	}

	// Clear output if option is set, and follow the run's output
	if r.spec.ClearBeforeRun {
		r.outputView.Clear()
	}
	r.outputView.FollowEnd()

	// Get writer for output
	writer := r.outputView.GetWriter()

	// Snapshot the spec on the event loop so the options modal toggling its
	// fields mid-run cannot race with the run goroutine reading them. The same
	// for the config, which a reload replaces.
	specSnapshot := *r.spec
	config := misc.Config
	canceler := run.NewCanceler()
	r.canceler = canceler

	// Run each task
	go func() {
		defer r.running.Store(false)
		runTasksInView(config, canceler, selectedTasks, selectedServers, writer, specSnapshot)
		misc.App.QueueUpdateDraw(func() {})
	}()
}

// Restore keeps the state of old, this page before a reload: the selections,
// filters and changed options
func (r *TRunPage) Restore(old *TRunPage) {
	// A run that's still going on blocks Ctrl-R on this page too
	r.running = old.running
	r.canceler = old.canceler
	if r.running.Load() {
		r.outputView.Write(runFromBeforeReload)
	}
	r.taskData.Restore(old.taskData)
	r.serverData.Restore(old.serverData)
	r.spec.Restore(old.spec)
}

// optionsSpec returns the spec the Options view shows: the first selected
// task's, else the default spec
func (r *TRunPage) optionsSpec() dao.Spec {
	if tasks := r.taskData.GetSelectedTaskObjects(); len(tasks) > 0 {
		return tasks[0].Spec
	}
	return views.DefaultSpec()
}

func (r *TRunPage) describeItem() {
	currentFocus := misc.App.GetFocus()

	// Check if task table or tree is focused
	if currentFocus == r.taskData.TaskTableView.Table || currentFocus == r.taskData.TaskTreeView.Tree {
		r.describeTask()
		return
	}

	// Check if server table or tree is focused
	if currentFocus == r.serverData.ServerTableView.Table || currentFocus == r.serverData.ServerTreeView.Tree {
		r.describeServer()
		return
	}
}

func (r *TRunPage) describeTask() {
	var taskID string

	if r.taskData.TaskStyle == "task-table" {
		row, _ := r.taskData.TaskTableView.Table.GetSelection()
		if row < 1 {
			return
		}

		tasks := r.taskData.GetFilteredTasks()
		if row-1 >= len(tasks) {
			return
		}
		taskID = tasks[row-1].ID
	} else {
		node := r.taskData.TaskTreeView.Tree.GetCurrentNode()
		if node == nil {
			return
		}
		ref := node.GetReference()
		if ref == nil {
			return
		}
		taskID = ref.(string)
	}

	// Get full task from config for complete info
	fullTask, err := misc.Config.GetTask(taskID)
	if err != nil {
		return
	}

	components.OpenTextModal("describe-modal", views.TaskDescription(*fullTask), fullTask.Name)
}

func (r *TRunPage) describeServer() {
	var serverName string

	if r.serverData.ServerStyle == "server-table" {
		row, _ := r.serverData.ServerTableView.Table.GetSelection()
		if row < 1 {
			return
		}

		servers := r.serverData.GetFilteredServers()
		if row-1 >= len(servers) {
			return
		}
		serverName = servers[row-1].Name
	} else {
		node := r.serverData.ServerTreeView.Tree.GetCurrentNode()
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
