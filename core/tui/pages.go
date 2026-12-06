package tui

import (
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
	"github.com/alajmo/sake/core/tui/pages"
	"github.com/alajmo/sake/core/tui/views"
)

// tuiPages are the TUI's pages, kept to restore their state after a reload
type tuiPages struct {
	run     *pages.TRunPage
	exec    *pages.TExecPage
	servers *pages.TServerPage
	tasks   *pages.TTaskPage
}

// restore keeps the state of old, the pages before a reload
func (p *tuiPages) restore(old *tuiPages) {
	p.run.Restore(old.run)
	p.exec.Restore(old.exec)
	p.servers.Restore(old.servers)
	p.tasks.Restore(old.tasks)
}

func createPages(
	servers []dao.Server,
	serverTags []string,
	tasks []dao.Task,
) (*tview.Pages, *tuiPages) {
	appPages := tview.NewPages()
	navPane := createNav()

	// Each page constructor creates and registers its own search input here;
	// reset the registry so a reload does not retain inputs from a prior build.
	misc.PageSearch = map[string]*tview.InputField{}

	created := &tuiPages{
		run:     pages.CreateRunPage(tasks, servers, serverTags),
		exec:    pages.CreateExecPage(servers, serverTags),
		servers: pages.CreateServersPage(servers, serverTags),
		tasks:   pages.CreateTasksPage(tasks),
	}

	misc.MainPage = tview.NewPages().
		AddPage("run", created.run.Root, true, true).
		AddPage("exec", created.exec.Root, true, false).
		AddPage("servers", created.servers.Root, true, false).
		AddPage("tasks", created.tasks.Root, true, false)

	mainLayout := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(navPane, 2, 1, false).
		AddItem(misc.MainPage, 0, 1, true)
	appPages.AddPage("main", mainLayout, true, true)

	SwitchToPage("run")

	return appPages, created
}

func createNav() *tview.Flex {
	// Buttons
	misc.RunBtn = components.CreateButton("Run")
	misc.RunBtn.SetSelectedFunc(func() {
		SwitchToPage("run")
		misc.App.SetFocus(*misc.RunLastFocus)
	})

	misc.ExecBtn = components.CreateButton("Exec")
	misc.ExecBtn.SetSelectedFunc(func() {
		SwitchToPage("exec")
		misc.App.SetFocus(*misc.ExecLastFocus)
	})

	misc.ServerBtn = components.CreateButton("Servers")
	misc.ServerBtn.SetSelectedFunc(func() {
		SwitchToPage("servers")
		misc.App.SetFocus(*misc.ServersLastFocus)
	})

	misc.TaskBtn = components.CreateButton("Tasks")
	misc.TaskBtn.SetSelectedFunc(func() {
		SwitchToPage("tasks")
		misc.App.SetFocus(*misc.TasksLastFocus)
	})

	misc.OverviewBtn = components.CreateButton("Overview")
	misc.OverviewBtn.SetSelectedFunc(func() {
		views.ShowOverviewModal()
	})

	misc.HelpBtn = components.CreateButton("Help")
	misc.HelpBtn.SetSelectedFunc(func() {
		views.ShowHelpModal()
	})

	// Left
	left := tview.NewFlex().
		SetDirection(tview.FlexColumn).
		AddItem(misc.RunBtn, 7, 0, false).
		AddItem(misc.ExecBtn, 8, 0, false).
		AddItem(misc.ServerBtn, 11, 0, false).
		AddItem(misc.TaskBtn, 9, 0, false)

	// Right
	right := tview.NewFlex().
		SetDirection(tview.FlexColumn).
		AddItem(misc.OverviewBtn, 8, 0, false).
		AddItem(nil, 4, 0, false).
		AddItem(misc.HelpBtn, 4, 0, false)

	// Nav
	navPane := tview.NewFlex().
		SetDirection(tview.FlexColumn).
		AddItem(left, 0, 1, false).
		AddItem(nil, 0, 1, false).
		AddItem(right, 16, 0, false)
	navPane.SetBorderPadding(0, 1, 1, 1)

	return navPane
}

// focusPage shows the page pageName, with the focus on the pane it last had
func focusPage(pageName string) {
	SwitchToPage(pageName)
	switch pageName {
	case "run":
		misc.App.SetFocus(*misc.RunLastFocus)
	case "exec":
		misc.App.SetFocus(*misc.ExecLastFocus)
	case "servers":
		misc.App.SetFocus(*misc.ServersLastFocus)
	case "tasks":
		misc.App.SetFocus(*misc.TasksLastFocus)
	}
}

func SwitchToPage(pageName string) {
	misc.MainPage.SwitchToPage(pageName)

	// Point the global Search handle at the page we're switching to so search,
	// ShowSearch/EmptySearch and the "is search focused" checks all act on the
	// active page's own input.
	if search, ok := misc.PageSearch[pageName]; ok {
		misc.Search = search
	}

	switch pageName {
	case "servers":
		components.SetActiveButtonStyle(misc.ServerBtn)
		components.SetInactiveButtonStyle(misc.TaskBtn)
		components.SetInactiveButtonStyle(misc.RunBtn)
		components.SetInactiveButtonStyle(misc.ExecBtn)
		components.SetInactiveButtonStyle(misc.HelpBtn)
		components.SetInactiveButtonStyle(misc.OverviewBtn)
	case "tasks":
		components.SetActiveButtonStyle(misc.TaskBtn)
		components.SetInactiveButtonStyle(misc.ServerBtn)
		components.SetInactiveButtonStyle(misc.RunBtn)
		components.SetInactiveButtonStyle(misc.ExecBtn)
		components.SetInactiveButtonStyle(misc.HelpBtn)
		components.SetInactiveButtonStyle(misc.OverviewBtn)
	case "run":
		components.SetActiveButtonStyle(misc.RunBtn)
		components.SetInactiveButtonStyle(misc.ServerBtn)
		components.SetInactiveButtonStyle(misc.TaskBtn)
		components.SetInactiveButtonStyle(misc.ExecBtn)
		components.SetInactiveButtonStyle(misc.HelpBtn)
		components.SetInactiveButtonStyle(misc.OverviewBtn)
	case "exec":
		components.SetActiveButtonStyle(misc.ExecBtn)
		components.SetInactiveButtonStyle(misc.ServerBtn)
		components.SetInactiveButtonStyle(misc.TaskBtn)
		components.SetInactiveButtonStyle(misc.RunBtn)
		components.SetInactiveButtonStyle(misc.HelpBtn)
		components.SetInactiveButtonStyle(misc.OverviewBtn)
	}

	_, page := misc.MainPage.GetFrontPage()
	misc.App.SetFocus(page)
}
