package views

import (
	"slices"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui/misc"
)

// A task named like another task's ID, which the table shows by name
var selectionTestTasks = []dao.Task{
	{ID: "deploy", Name: "build"},
	{ID: "build", Name: "compile"},
}

func setSelectionTestConfig(t *testing.T) {
	previous := misc.Config
	misc.Config = &dao.Config{Tasks: selectionTestTasks}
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
