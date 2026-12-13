package views

import (
	"fmt"
	"slices"
	"strings"

	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
)

type TTask struct {
	// UI
	Page          *tview.Flex
	TaskTableView *components.TTable
	TaskTreeView  *components.TTree

	// Task
	Tasks           []dao.Task
	TasksFiltered   []dao.Task
	TasksSelected   map[string]bool
	selectedOrder   []string // The selected task IDs, in the order they were selected
	taskFilterValue *string
	Headers         []string
	ShowHeaders     bool
	TaskStyle       string
	// The title of the task panes, without the number of tasks
	titleName string

	// Misc
	Emitter *misc.EventEmitter
}

func CreateTasksData(
	tasks []dao.Task,
	headers []string,
	prefixNumber int,
	showTitle bool,
	showHeaders bool,
	selectEnabled bool,
) *TTask {
	t := &TTask{
		Tasks:           tasks,
		TasksFiltered:   tasks,
		TasksSelected:   make(map[string]bool),
		taskFilterValue: new(string),

		ShowHeaders: showHeaders,
		Headers:     headers,
		TaskStyle:   "task-table",

		Emitter: misc.NewEventEmitter(),
	}

	for _, task := range t.Tasks {
		t.TasksSelected[task.ID] = false
	}

	if showTitle && prefixNumber > 0 {
		t.titleName = fmt.Sprintf("[%d] Tasks", prefixNumber)
	} else if showTitle {
		t.titleName = "Tasks"
	}
	title := paneTitle(t.titleName, len(tasks), len(tasks))

	rows, ids := t.getTableRows()
	taskTable := t.CreateTasksTable(selectEnabled, title, headers, rows, ids)
	t.TaskTableView = taskTable

	nodes := t.getTreeHierarchy()
	taskTree := t.CreateTasksTree(selectEnabled, title, nodes)
	t.TaskTreeView = taskTree

	// Events
	t.Emitter.Subscribe("remove_task_filter", func(e misc.Event) {
		t.TaskTableView.ClearFilter()
		t.TaskTreeView.ClearFilter()
	})
	t.Emitter.Subscribe("remove_task_selections", func(event misc.Event) {
		t.clearTaskSelections()
	})
	t.Emitter.Subscribe("filter_tasks", func(e misc.Event) {
		t.filterTasks()
	})

	return t
}

func (t *TTask) CreateTasksTable(
	selectEnabled bool,
	title string,
	headers []string,
	rows [][]string,
	ids []string,
) *components.TTable {
	table := &components.TTable{
		Title:         title,
		ToggleEnabled: selectEnabled,
		ShowHeaders:   t.ShowHeaders,
		FilterValue:   t.taskFilterValue,
	}
	table.Create()
	table.Update(headers, rows, ids)

	// Methods
	table.IsRowSelected = func(id string) bool {
		return t.TasksSelected[id]
	}
	table.ToggleSelectRow = func(id string) {
		t.toggleSelectTask(id)
	}
	table.SelectAll = func() {
		t.selectAllTasks()
	}
	table.UnselectAll = func() {
		t.unselectAllTasks()
	}
	table.FilterRows = func() {
		t.filterTasks()
	}
	table.DescribeRow = func(id string) {
		t.showTaskDescModal(id)
	}
	table.EditRow = func(id string) {
		t.editTask(id)
	}
	return table
}

func (t *TTask) CreateTasksTree(
	selectEnabled bool,
	title string,
	nodes []components.TNode,
) *components.TTree {
	tree := &components.TTree{
		Title:         title,
		RootTitle:     "",
		SelectEnabled: selectEnabled,
		FilterValue:   t.taskFilterValue,
	}
	tree.Create()
	tree.UpdateTasks(nodes)
	tree.UpdateTasksStyle()

	tree.IsNodeSelected = func(id string) bool {
		return t.TasksSelected[id]
	}
	tree.ToggleSelectNode = func(id string) {
		t.toggleSelectTask(id)
	}
	tree.SelectAll = func() {
		t.selectAllTasks()
	}
	tree.UnselectAll = func() {
		t.unselectAllTasks()
	}
	tree.FilterNodes = func() {
		t.filterTasks()
	}
	tree.DescribeNode = func(id string) {
		t.showTaskDescModal(id)
	}
	tree.EditNode = func(id string) {
		t.editTask(id)
	}

	return tree
}

// getTableRows returns the rows of the shown tasks and their IDs, as names can
// differ from IDs and repeat
func (t *TTask) getTableRows() ([][]string, []string) {
	var rows = make([][]string, len(t.TasksFiltered))
	var ids = make([]string, len(t.TasksFiltered))
	for i, task := range t.TasksFiltered {
		rows[i] = make([]string, len(t.Headers))
		for j, header := range t.Headers {
			// The Task column shows the ID, which `sake run` takes, and Name
			// the name (GetValue gives the name for both)
			if strings.EqualFold(header, "task") {
				rows[i][j] = task.ID
			} else {
				rows[i][j] = task.GetValue(header, 0)
			}
		}
		ids[i] = task.ID
	}
	return rows, ids
}

func (t *TTask) getTreeHierarchy() []components.TNode {
	var nodes = []components.TNode{}
	for _, task := range t.TasksFiltered {
		parentNode := &components.TNode{
			DisplayName: task.ID,
			ID:          task.ID,
			Type:        "task",
			Children:    &[]components.TNode{},
		}

		// The task's `tasks:` list: other tasks, and commands. task.Tasks has
		// the commands they resolve to, which would repeat them.
		for _, ref := range task.TaskRefs {
			node := components.TNode{
				DisplayName: dao.SelectFirstNonEmpty(ref.Name, "cmd"),
				ID:          task.ID,
				Type:        "command",
				Children:    &[]components.TNode{},
			}
			if ref.Task != "" {
				node.DisplayName = ref.Task
				node.Type = "task-ref"
			}
			*parentNode.Children = append(*parentNode.Children, node)
		}

		// A task with cmd has no list, show its command
		if len(task.TaskRefs) == 0 {
			for _, subTask := range task.Tasks {
				*parentNode.Children = append(*parentNode.Children, components.TNode{
					DisplayName: dao.SelectFirstNonEmpty(subTask.Name, "cmd"),
					ID:          task.ID,
					Type:        "command",
					Children:    &[]components.TNode{},
				})
			}
		}

		nodes = append(nodes, *parentNode)
	}

	return nodes
}

func (t *TTask) toggleSelectTask(id string) {
	t.setSelected(id, !t.TasksSelected[id])
	t.TaskTableView.ToggleSelectCurrentRow(id)
	t.TaskTreeView.ToggleSelectCurrentNode(id)
}

func (t *TTask) filterTasks() {
	var finalTasks []dao.Task
	for _, task := range t.Tasks {
		if strings.Contains(strings.ToLower(task.ID), strings.ToLower(*t.taskFilterValue)) ||
			strings.Contains(strings.ToLower(task.Name), strings.ToLower(*t.taskFilterValue)) {
			finalTasks = append(finalTasks, task)
		}
	}
	t.TasksFiltered = finalTasks

	title := paneTitle(t.titleName, len(t.TasksFiltered), len(t.Tasks))
	t.TaskTableView.SetTitle(title)
	t.TaskTreeView.SetTitle(title)

	// Table
	rows, ids := t.getTableRows()
	t.TaskTableView.Update(t.Headers, rows, ids)
	t.TaskTableView.Table.ScrollToBeginning()
	t.TaskTableView.Table.Select(1, 0)

	// Tree
	taskTree := t.getTreeHierarchy()
	t.TaskTreeView.UpdateTasks(taskTree)
	t.TaskTreeView.UpdateTasksStyle()
	t.TaskTreeView.FocusFirst()
}

func (t *TTask) selectAllTasks() {
	for _, task := range t.TasksFiltered {
		t.setSelected(task.ID, true)
	}
	t.TaskTableView.UpdateRowStyle()
	t.TaskTreeView.UpdateTasksStyle()
}

func (t *TTask) unselectAllTasks() {
	for _, task := range t.TasksFiltered {
		t.setSelected(task.ID, false)
	}
	t.TaskTableView.UpdateRowStyle()
	t.TaskTreeView.UpdateTasksStyle()
}

// clearTaskSelections unselects every task, also the ones the filter hides
func (t *TTask) clearTaskSelections() {
	for id := range t.TasksSelected {
		t.setSelected(id, false)
	}
	t.TaskTableView.UpdateRowStyle()
	t.TaskTreeView.UpdateTasksStyle()
}

func (t *TTask) showTaskDescModal(id string) {
	task, err := misc.Config.GetTask(id)
	if err != nil {
		return
	}

	components.OpenTextModal("task-description-modal", TaskDescription(*task), task.Name)
}

// TaskDescription returns the text of task's describe modal
func TaskDescription(task dao.Task) string {
	// The entries of the task's `tasks:` list: other tasks, and commands.
	// task.Tasks has the commands they resolve to, which would repeat them.
	var subTasks []misc.SubTaskInfo
	for _, ref := range task.TaskRefs {
		subTasks = append(subTasks, misc.SubTaskInfo{
			Name:  ref.Name,
			Desc:  ref.Desc,
			Cmd:   ref.Cmd,
			Task:  ref.Task,
			IsRef: ref.Task != "",
		})
	}

	return misc.FormatTaskBlock(
		task.Name,
		task.Desc,
		task.Cmd,
		task.Local,
		task.TTY,
		task.Attach,
		task.LocalDir,
		task.RemoteDir,
		task.Shell,
		task.GetValue("become", 0),
		task.BecomeUser,
		task.Envs,
		task.Target.Tags,
		subTasks,
		task.Spec.Name,
		task.Target.Name,
		task.Theme.Name,
	)
}

func (t *TTask) editTask(id string) {
	var editErr error
	misc.App.Suspend(func() {
		editErr = misc.Config.EditTask(id)
	})
	if editErr != nil {
		components.OpenErrorModal("edit-error-modal", editErr, "Edit Error")
		return
	}

	// Re-read the config so the edit is reflected in the in-memory config used
	// by subsequent runs and the visible UI, even when --reload is not enabled.
	// Run in a goroutine (like F5) so the disk I/O does not block the event loop;
	// Reload marshals the UI rebuild back onto it via QueueUpdateDraw.
	if misc.ReloadConfig != nil {
		go misc.ReloadConfig()
	}
}

// Restore keeps the selections and the filter of old, this view before a
// reload, for the tasks that are still there
func (t *TTask) Restore(old *TTask) {
	exists := make(map[string]bool, len(t.Tasks))
	for _, task := range t.Tasks {
		exists[task.ID] = true
	}
	for _, id := range old.selectedOrder {
		if exists[id] {
			t.setSelected(id, true)
		}
	}
	*t.taskFilterValue = *old.taskFilterValue
	t.filterTasks()
}

// GetFilteredTasks returns the tasks shown after filtering
func (t *TTask) GetFilteredTasks() []dao.Task {
	return t.TasksFiltered
}

// GetSelectedTaskObjects returns the selected tasks the filter shows, in the
// order they were selected, as `sake run b a` runs b first. A run never
// includes a task that isn't on screen.
func (t *TTask) GetSelectedTaskObjects() []dao.Task {
	shown := make(map[string]dao.Task, len(t.TasksFiltered))
	for _, task := range t.TasksFiltered {
		shown[task.ID] = task
	}

	var selected []dao.Task
	for _, id := range t.selectedOrder {
		if task, found := shown[id]; found {
			selected = append(selected, task)
		}
	}
	return selected
}

// setSelected selects or unselects the task id, keeping the order of the
// selections
func (t *TTask) setSelected(id string, selected bool) {
	if t.TasksSelected[id] == selected {
		return
	}
	t.TasksSelected[id] = selected
	if selected {
		t.selectedOrder = append(t.selectedOrder, id)
	} else {
		t.selectedOrder = slices.DeleteFunc(t.selectedOrder, func(s string) bool { return s == id })
	}
}
