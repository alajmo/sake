package views

import (
	"slices"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
)

// A task named like another task's ID, which the table shows by name
var selectionTestTasks = []dao.Task{
	{ID: "deploy", Name: "build"},
	{ID: "build", Name: "compile"},
}

var selectionTestServers = []dao.Server{
	{Name: "web", Host: "10.0.0.1", Tags: []string{"web"}},
	{Name: "db", Host: "10.0.1.1", Tags: []string{"db"}},
}

func setSelectionTestConfig(t *testing.T) {
	previous := misc.Config
	misc.Config = &dao.Config{Tasks: selectionTestTasks, Servers: selectionTestServers}
	t.Cleanup(func() { misc.Config = previous })
}

func pressEnter(table *tview.Table) {
	table.GetInputCapture()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
}

func taskIDs(tasks []dao.Task) []string {
	var ids []string
	for _, task := range tasks {
		ids = append(ids, task.ID)
	}
	return ids
}

func serverNames(servers []dao.Server) []string {
	var names []string
	for _, server := range servers {
		names = append(names, server.Name)
	}
	return names
}

// The task table selects the task of the row, not a task whose ID is the name
// the row shows
func TestTaskTableSelectsTaskOfRow(t *testing.T) {
	setSelectionTestConfig(t)
	data := CreateTasksData(selectionTestTasks, []string{"Task", "Description"}, 1, true, true, true)

	data.TaskTableView.Table.Select(1, 0)
	pressEnter(data.TaskTableView.Table)

	if got := taskIDs(data.GetSelectedTaskObjects()); !slices.Equal(got, []string{"deploy"}) {
		t.Errorf("selected tasks are %v, want [deploy]", got)
	}
}

// A run takes only the selected tasks the filter shows, and clearing the
// selections clears the hidden ones too
func TestSelectedTasksHiddenByFilter(t *testing.T) {
	setSelectionTestConfig(t)
	data := CreateTasksData(selectionTestTasks, []string{"Task", "Description"}, 1, true, true, true)
	data.toggleSelectTask("deploy")
	data.toggleSelectTask("build")

	*data.taskFilterValue = "compile"
	data.filterTasks()
	if got := taskIDs(data.GetSelectedTaskObjects()); !slices.Equal(got, []string{"build"}) {
		t.Errorf("selected tasks are %v, want [build]", got)
	}

	data.Emitter.PublishAndWait(misc.Event{Name: "remove_task_selections"})
	*data.taskFilterValue = ""
	data.filterTasks()
	if got := taskIDs(data.GetSelectedTaskObjects()); len(got) > 0 {
		t.Errorf("selected tasks are %v after clearing the selections", got)
	}
}

// A run takes only the selected servers the filters show, and clearing the
// selections clears the hidden ones too
func TestSelectedServersHiddenByFilter(t *testing.T) {
	setSelectionTestConfig(t)
	data := CreateServersData(selectionTestServers, []string{"db", "web"}, []string{"Server", "Host"}, 1, true, true, true, true)
	data.ServersSelected["web"] = true
	data.ServersSelected["db"] = true

	data.ServerTagsSelected["db"] = true
	data.filterServers()
	if got := serverNames(data.GetSelectedServerObjects()); !slices.Equal(got, []string{"db"}) {
		t.Errorf("selected servers are %v with tag db, want [db]", got)
	}

	data.ServerTagsSelected["db"] = false
	*data.serverFilterValue = "we"
	data.filterServers()
	if got := serverNames(data.GetSelectedServerObjects()); !slices.Equal(got, []string{"web"}) {
		t.Errorf("selected servers are %v with filter we, want [web]", got)
	}

	data.Emitter.PublishAndWait(misc.Event{Name: "remove_server_selections"})
	*data.serverFilterValue = ""
	data.filterServers()
	if got := serverNames(data.GetSelectedServerObjects()); len(got) > 0 {
		t.Errorf("selected servers are %v after clearing the selections", got)
	}
}

// treeServerNames returns the names of the servers in the tree's nodes
func treeServerNames(nodes []components.TNode) []string {
	var names []string
	for _, node := range nodes {
		if node.Type == "group" {
			for _, child := range *node.Children {
				names = append(names, child.ID)
			}
		} else {
			names = append(names, node.ID)
		}
	}
	slices.Sort(names)
	return names
}

// The tree shows every server, also when IP and hostname hosts are mixed
func TestServerTreeShowsAllServers(t *testing.T) {
	setSelectionTestConfig(t)
	for _, servers := range [][]dao.Server{
		// IP grouping is used
		{{Name: "api", Host: "10.0.0.2"}, {Name: "db", Host: "db.example.com"}, {Name: "web", Host: "10.0.0.1"}},
		// Hostname grouping is used
		{{Name: "api", Host: "api.example.com"}, {Name: "db", Host: "10.0.0.1"}, {Name: "web", Host: "web.example.com"}},
	} {
		data := CreateServersData(servers, nil, []string{"Server", "Host"}, 1, true, true, true, false)
		if got := treeServerNames(data.getServerTreeHierarchy()); !slices.Equal(got, []string{"api", "db", "web"}) {
			t.Errorf("tree shows %v, want [api db web]", got)
		}
	}
}

// With a filter set, the cursor stays on its row when the pane gets focus
// again, such as after closing a modal
func TestFilteredPaneKeepsCursorOnFocus(t *testing.T) {
	setSelectionTestConfig(t)
	servers := []dao.Server{{Name: "web1", Host: "web1"}, {Name: "web2", Host: "web2"}, {Name: "web3", Host: "web3"}, {Name: "db", Host: "db"}}
	data := CreateServersData(servers, nil, []string{"Server", "Host"}, 1, true, true, true, false)
	noDelegate := func(tview.Primitive) {}

	data.ServerTableView.Filter.SetText("web")
	data.ServerTableView.Table.Select(3, 0)
	data.ServerTableView.Table.Focus(noDelegate)
	if row, _ := data.ServerTableView.Table.GetSelection(); row != 3 {
		t.Errorf("table cursor is on row %d, want 3", row)
	}

	data.ServerTreeView.Filter.SetText("web")
	children := data.ServerTreeView.RootNode.GetChildren()
	last := children[len(children)-1]
	data.ServerTreeView.Tree.SetCurrentNode(last)
	data.ServerTreeView.Tree.Focus(noDelegate)
	if current := data.ServerTreeView.Tree.GetCurrentNode(); current != last {
		t.Errorf("tree cursor is on %q, want %q", current.GetText(), last.GetText())
	}
}

// Selected tasks run in the order they were selected, also after a reload
func TestSelectedTasksInSelectionOrder(t *testing.T) {
	setSelectionTestConfig(t)
	// The config has deploy before build
	data := CreateTasksData(selectionTestTasks, []string{"Task"}, 1, true, true, true)

	data.toggleSelectTask("build")
	data.toggleSelectTask("deploy")
	if got := taskIDs(data.GetSelectedTaskObjects()); !slices.Equal(got, []string{"build", "deploy"}) {
		t.Errorf("selected tasks are %v, want [build deploy]", got)
	}

	// Selecting build again puts it last
	data.toggleSelectTask("build")
	data.toggleSelectTask("build")
	if got := taskIDs(data.GetSelectedTaskObjects()); !slices.Equal(got, []string{"deploy", "build"}) {
		t.Errorf("selected tasks are %v, want [deploy build]", got)
	}

	reloaded := CreateTasksData(selectionTestTasks, []string{"Task"}, 1, true, true, true)
	reloaded.Restore(data)
	if got := taskIDs(reloaded.GetSelectedTaskObjects()); !slices.Equal(got, []string{"deploy", "build"}) {
		t.Errorf("selected tasks after a reload are %v, want [deploy build]", got)
	}
}
