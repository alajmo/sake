package pages

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/run"
	"github.com/alajmo/sake/core/tui/misc"
)

// findFilter returns the first input field in p, other than the page's search
func findFilter(p tview.Primitive) *tview.InputField {
	switch p := p.(type) {
	case *tview.InputField:
		for _, search := range misc.PageSearch {
			if p == search {
				return nil
			}
		}
		return p
	case *tview.Flex:
		for i := 0; i < p.GetItemCount(); i++ {
			if filter := findFilter(p.GetItem(i)); filter != nil {
				return filter
			}
		}
	case *tview.Pages:
		for _, name := range p.GetPageNames(false) {
			if filter := findFilter(p.GetPage(name)); filter != nil {
				return filter
			}
		}
	}
	return nil
}

// Keys typed in a filter are text, not the page's shortcuts
func TestPagesPassKeysToFilter(t *testing.T) {
	previousApp, previousSearch := misc.App, misc.PageSearch
	misc.App = tview.NewApplication()
	misc.PageSearch = map[string]*tview.InputField{}
	t.Cleanup(func() { misc.App, misc.PageSearch = previousApp, previousSearch })

	tasks := []dao.Task{{ID: "hello", Name: "hello"}}
	servers := []dao.Server{{Name: "web", Host: "web"}}
	pages := map[string]*tview.Flex{
		"run":     CreateRunPage(tasks, servers, nil).Root,
		"exec":    CreateExecPage(servers, nil).Root,
		"servers": CreateServersPage(servers, nil).Root,
		"tasks":   CreateTasksPage(tasks).Root,
	}

	for name, page := range pages {
		filter := findFilter(page)
		if filter == nil {
			t.Fatalf("%s page has no filter", name)
		}
		misc.App.SetFocus(filter)

		for _, key := range []rune{'C', '1', 'd'} {
			event := tcell.NewEventKey(tcell.KeyRune, key, tcell.ModNone)
			if page.GetInputCapture()(event) != event {
				t.Errorf("%s page takes %q typed in a filter", name, key)
			}
		}
	}
}

// A reload keeps the selections, filters and changed options of a page. A
// server named like before but with another host, as with `hosts:` or an
// inventory, isn't selected.
func TestPagesRestoreState(t *testing.T) {
	previousApp, previousSearch := misc.App, misc.PageSearch
	misc.App = tview.NewApplication()
	misc.PageSearch = map[string]*tview.InputField{}
	t.Cleanup(func() { misc.App, misc.PageSearch = previousApp, previousSearch })

	tasks := []dao.Task{{ID: "deploy", Name: "deploy"}, {ID: "restart", Name: "restart"}}
	servers := []dao.Server{
		{Name: "web-0", Host: "10.0.0.1", Tags: []string{"web"}},
		{Name: "web-1", Host: "10.0.0.2", Tags: []string{"web"}},
		{Name: "db", Host: "10.0.1.1", Tags: []string{"db"}},
	}
	tags := []string{"db", "web"}

	old := CreateRunPage(tasks, servers, tags)
	old.taskData.TaskTableView.ToggleSelectRow("deploy")
	for _, server := range servers {
		old.serverData.ServersSelected[server.Name] = true
	}
	old.serverData.ServerTagsSelected["web"] = true
	old.spec.Output = "table"
	old.spec.Changed.Output = true
	old.spec.ClearBeforeRun = true

	oldExec := CreateExecPage(servers, tags)
	oldExec.commandArea.SetText("uptime", true)

	// The reloaded config, where web-1 is another host
	reloaded := slices.Clone(servers)
	reloaded[1].Host = "10.0.0.9"
	run := CreateRunPage(tasks, reloaded, tags)
	run.Restore(old)
	exec := CreateExecPage(reloaded, tags)
	exec.Restore(oldExec)

	var selectedTasks, selectedServers, shownServers []string
	for _, task := range run.taskData.GetSelectedTaskObjects() {
		selectedTasks = append(selectedTasks, task.ID)
	}
	for _, server := range run.serverData.GetSelectedServerObjects() {
		selectedServers = append(selectedServers, server.Name)
	}
	for _, server := range run.serverData.GetFilteredServers() {
		shownServers = append(shownServers, server.Name)
	}

	if !slices.Equal(selectedTasks, []string{"deploy"}) {
		t.Errorf("selected tasks are %v, want [deploy]", selectedTasks)
	}
	// db is selected, but the tag filter hides it
	if !slices.Equal(selectedServers, []string{"web-0"}) || !slices.Equal(shownServers, []string{"web-0", "web-1"}) {
		t.Errorf("selected servers are %v and shown %v, want [web-0] and [web-0 web-1]", selectedServers, shownServers)
	}
	clearBeforeRun := run.spec.View.GetItem(2).(*tview.Checkbox)
	if run.spec.Output != "table" || !run.spec.Changed.Output || !run.spec.ClearBeforeRun || !clearBeforeRun.IsChecked() {
		t.Errorf("options are %+v, want the changed output and Clear Before Run", run.spec.Changed)
	}
	if command := exec.commandArea.GetText(); command != "uptime" {
		t.Errorf("command is %q, want uptime", command)
	}
}

// A run that's going on during a reload blocks Ctrl-R on the new page until
// it's done
func TestPagesRestoreRunning(t *testing.T) {
	previousApp, previousSearch := misc.App, misc.PageSearch
	misc.App = tview.NewApplication()
	misc.PageSearch = map[string]*tview.InputField{}
	t.Cleanup(func() { misc.App, misc.PageSearch = previousApp, previousSearch })

	tasks := []dao.Task{{ID: "deploy", Name: "deploy"}}
	servers := []dao.Server{{Name: "web", Host: "web"}}

	oldRun, oldExec := CreateRunPage(tasks, servers, nil), CreateExecPage(servers, nil)
	oldRun.running.Store(true)
	oldExec.running.Store(true)
	run, exec := CreateRunPage(tasks, servers, nil), CreateExecPage(servers, nil)
	run.Restore(oldRun)
	exec.Restore(oldExec)
	if !run.running.Load() || !exec.running.Load() {
		t.Fatal("the run going on doesn't block the new pages")
	}
	for name, output := range map[string]*tview.TextView{"run": run.outputView.Output, "exec": exec.outputView.Output} {
		if !strings.Contains(output.GetText(true), "still going on") {
			t.Errorf("the %s page doesn't say a run is going on", name)
		}
	}

	// Ctrl-R on the Run page shows the output, which says so
	misc.App.SetFocus(run.taskData.TaskTableView.Table)
	run.Root.GetInputCapture()(tcell.NewEventKey(tcell.KeyCtrlR, 0, tcell.ModNone))
	if misc.App.GetFocus() != run.outputView.Output {
		t.Error("Ctrl-R during a run doesn't show the output")
	}

	// The run's goroutine is done
	oldRun.running.Store(false)
	oldExec.running.Store(false)
	if run.running.Load() || exec.running.Load() {
		t.Error("the new pages stay blocked after the run is done")
	}
}

// The Exec page runs a command with the config's default spec and theme, as
// `sake exec` does
func TestCommandTaskUsesDefaults(t *testing.T) {
	previous := misc.Config
	t.Cleanup(func() { misc.Config = previous })

	spec, theme := dao.DEFAULT_SPEC, dao.DEFAULT_THEME
	spec.Output = "table"
	theme.Text.Prefix = "custom"
	misc.Config = &dao.Config{Specs: []dao.Spec{spec}, Themes: []dao.Theme{theme}}

	task := commandTask("uptime")
	if task.Spec.Output != "table" || task.Theme.Text.Prefix != "custom" {
		t.Errorf("command runs with output %q and prefix %q, want the config's default spec and theme", task.Spec.Output, task.Theme.Text.Prefix)
	}
}

// On the Exec page, the number keys focus the panes with those numbers
func TestExecPagePaneNumbers(t *testing.T) {
	previousApp, previousSearch := misc.App, misc.PageSearch
	misc.App = tview.NewApplication()
	misc.PageSearch = map[string]*tview.InputField{}
	t.Cleanup(func() { misc.App, misc.PageSearch = previousApp, previousSearch })

	exec := CreateExecPage([]dao.Server{{Name: "web", Host: "web", Tags: []string{"web"}}}, []string{"web"})
	titles := map[rune]string{
		'1': exec.commandArea.GetTitle(),
		'2': exec.outputView.Root.GetTitle(),
		'3': exec.serverData.ServerTableView.Root.GetTitle(),
		'4': exec.serverData.TagView.Root.GetTitle(),
	}
	panes := map[rune]tview.Primitive{
		'1': exec.commandArea,
		'2': exec.outputView.Output,
		'3': exec.serverData.ServerTableView.Table,
		'4': exec.serverData.TagView.List,
	}

	misc.App.SetFocus(exec.serverData.ServerTableView.Table)
	for key, pane := range panes {
		if shown := misc.ShownText(titles[key]); !strings.Contains(shown, "["+string(key)+"]") {
			t.Errorf("pane %c is titled %q", key, shown)
		}
		exec.Root.GetInputCapture()(tcell.NewEventKey(tcell.KeyRune, key, tcell.ModNone))
		if misc.App.GetFocus() != pane {
			t.Errorf("%c focuses another pane", key)
		}
		misc.App.SetFocus(exec.serverData.ServerTableView.Table)
	}
}

// On the Exec page, Ctrl-X in the command area is the text area's cut, and
// elsewhere clears the output
func TestExecPageCtrlX(t *testing.T) {
	previousApp, previousSearch := misc.App, misc.PageSearch
	misc.App = tview.NewApplication()
	misc.PageSearch = map[string]*tview.InputField{}
	t.Cleanup(func() { misc.App, misc.PageSearch = previousApp, previousSearch })

	exec := CreateExecPage([]dao.Server{{Name: "web", Host: "web"}}, nil)
	exec.outputView.Write("output\n")
	ctrlX := tcell.NewEventKey(tcell.KeyCtrlX, 0, tcell.ModNone)

	misc.App.SetFocus(exec.commandArea)
	if exec.Root.GetInputCapture()(ctrlX) != ctrlX || exec.outputView.Output.GetText(true) == "" {
		t.Error("Ctrl-X in the command area clears the output")
	}

	misc.App.SetFocus(exec.serverData.ServerTableView.Table)
	exec.Root.GetInputCapture()(ctrlX)
	if exec.outputView.Output.GetText(true) != "" {
		t.Error("Ctrl-X outside the command area doesn't clear the output")
	}
}

// Ctrl-E typed in a filter is the filter's (end of line), it doesn't switch
// the pane between table and tree
func TestFilterKeepsCtrlE(t *testing.T) {
	previousApp, previousSearch := misc.App, misc.PageSearch
	misc.App = tview.NewApplication()
	misc.PageSearch = map[string]*tview.InputField{}
	t.Cleanup(func() { misc.App, misc.PageSearch = previousApp, previousSearch })

	tasks := []dao.Task{{ID: "hello", Name: "hello"}}
	servers := []dao.Server{{Name: "web", Host: "web"}}
	run, exec := CreateRunPage(tasks, servers, nil), CreateExecPage(servers, nil)
	serversPage, tasksPage := CreateServersPage(servers, nil), CreateTasksPage(tasks)

	ctrlE := tcell.NewEventKey(tcell.KeyCtrlE, 0, tcell.ModNone)
	for name, pane := range map[string]struct {
		root   *tview.Flex
		filter *tview.InputField
		style  func() string
	}{
		"run tasks":   {run.Root, run.taskData.TaskTableView.Filter, func() string { return run.taskData.TaskStyle }},
		"run servers": {run.Root, run.serverData.ServerTableView.Filter, func() string { return run.serverData.ServerStyle }},
		"exec":        {exec.Root, exec.serverData.ServerTableView.Filter, func() string { return exec.serverData.ServerStyle }},
		"servers":     {serversPage.Root, serversPage.serverData.ServerTableView.Filter, func() string { return serversPage.serverData.ServerStyle }},
		"tasks":       {tasksPage.Root, tasksPage.taskData.TaskTableView.Filter, func() string { return tasksPage.taskData.TaskStyle }},
	} {
		misc.App.SetFocus(pane.filter)
		pane.root.InputHandler()(ctrlE, func(p tview.Primitive) { misc.App.SetFocus(p) })
		if style := pane.style(); !strings.HasSuffix(style, "-table") || misc.App.GetFocus() != pane.filter {
			t.Errorf("%s: Ctrl-E in the filter switches the pane to %s", name, style)
		}
	}
}

// Ctrl-G cancels the run going on, on the Run and Exec pages
func TestPagesCancelRun(t *testing.T) {
	previousApp, previousSearch := misc.App, misc.PageSearch
	misc.App = tview.NewApplication()
	misc.PageSearch = map[string]*tview.InputField{}
	t.Cleanup(func() { misc.App, misc.PageSearch = previousApp, previousSearch })

	tasks := []dao.Task{{ID: "deploy", Name: "deploy"}}
	servers := []dao.Server{{Name: "web", Host: "web"}}
	runPage, execPage := CreateRunPage(tasks, servers, nil), CreateExecPage(servers, nil)
	ctrlG := tcell.NewEventKey(tcell.KeyCtrlG, 0, tcell.ModNone)

	for name, page := range map[string]struct {
		root     *tview.Flex
		running  *atomic.Bool
		canceler **run.Canceler
		output   *tview.TextView
	}{
		"run":  {runPage.Root, runPage.running, &runPage.canceler, runPage.outputView.Output},
		"exec": {execPage.Root, execPage.running, &execPage.canceler, execPage.outputView.Output},
	} {
		// No run going on
		page.root.GetInputCapture()(ctrlG)

		*page.canceler = run.NewCanceler()
		page.running.Store(true)
		page.root.GetInputCapture()(ctrlG)
		if !(*page.canceler).Canceled() || !strings.Contains(page.output.GetText(true), "Canceling the run") {
			t.Errorf("%s: Ctrl-G doesn't cancel the run", name)
		}
	}
}
