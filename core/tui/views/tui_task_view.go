package views

import (
	"fmt"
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
	taskFilterValue *string
	Headers         []string
	ShowHeaders     bool
	TaskStyle       string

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

	title := ""
	if showTitle && prefixNumber > 0 {
		title = fmt.Sprintf("[%d] Tasks (%d)", prefixNumber, len(tasks))
	} else if showTitle {
		title = fmt.Sprintf("Tasks (%d)", len(tasks))
	}

	rows := t.getTableRows()
	taskTable := t.CreateTasksTable(selectEnabled, title, headers, rows)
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
		t.unselectAllTasks()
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
) *components.TTable {
	table := &components.TTable{
		Title:         title,
		ToggleEnabled: selectEnabled,
		ShowHeaders:   t.ShowHeaders,
		FilterValue:   t.taskFilterValue,
	}
	table.Create()
	table.Update(headers, rows)

	// Methods
	table.IsRowSelected = func(name string) bool {
		// name is the displayed task Name (column 0); normalize to the canonical
		// task.ID so the table reflects the same selection set as the tree and run.
		task, err := misc.Config.GetTaskByNameOrID(name)
		if err != nil {
			return false
		}
		return t.TasksSelected[task.ID]
	}
	table.ToggleSelectRow = func(name string) {
		t.toggleSelectTask(name)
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
	table.DescribeRow = func(taskName string) {
		if taskName != "" {
			t.showTaskDescModal(taskName)
		}
	}
	table.EditRow = func(taskName string) {
		if taskName != "" {
			t.editTask(taskName)
		}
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

	tree.IsNodeSelected = func(name string) bool {
		return t.TasksSelected[name]
	}
	tree.ToggleSelectNode = func(name string) {
		t.toggleSelectTask(name)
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
	tree.DescribeNode = func(taskName string) {
		if taskName != "" {
			t.showTaskDescModal(taskName)
		}
	}
	tree.EditNode = func(taskName string) {
		if taskName != "" {
			t.editTask(taskName)
		}
	}

	return tree
}

func (t *TTask) getTableRows() [][]string {
	var rows = make([][]string, len(t.TasksFiltered))
	for i, task := range t.TasksFiltered {
		rows[i] = make([]string, len(t.Headers))
		for j, header := range t.Headers {
			rows[i][j] = task.GetValue(header, 0)
		}
	}
	return rows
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

		// Sub-tasks
		for _, subTask := range task.Tasks {
			var node *components.TNode
			if subTask.Name != "" {
				node = &components.TNode{
					DisplayName: subTask.Name,
					ID:          task.ID,
					Type:        "command",
					Children:    &[]components.TNode{},
				}
			} else {
				node = &components.TNode{
					DisplayName: "cmd",
					ID:          task.ID,
					Type:        "command",
					Children:    &[]components.TNode{},
				}
			}
			*parentNode.Children = append(*parentNode.Children, *node)
		}

		// Task refs
		for _, ref := range task.TaskRefs {
			node := &components.TNode{
				DisplayName: ref.Task,
				ID:          task.ID,
				Type:        "task-ref",
				Children:    &[]components.TNode{},
			}
			*parentNode.Children = append(*parentNode.Children, *node)
		}

		nodes = append(nodes, *parentNode)
	}

	return nodes
}

func (t *TTask) toggleSelectTask(name string) {
	// name is the table's displayed Name or the tree's node ID; normalize to the
	// canonical task.ID so selection matches selectAllTasks, the tree, and
	// GetSelectedTaskObjects (the set that actually runs).
	task, err := misc.Config.GetTaskByNameOrID(name)
	if err != nil {
		return
	}
	t.TasksSelected[task.ID] = !t.TasksSelected[task.ID]
	// Each view finds its row/node by its own identifier: the table by the
	// displayed Name (column 0), the tree by the node ID.
	t.TaskTableView.ToggleSelectCurrentRow(task.Name)
	t.TaskTreeView.ToggleSelectCurrentNode(task.ID)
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

	// Table
	rows := t.getTableRows()
	t.TaskTableView.Update(t.Headers, rows)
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
		t.TasksSelected[task.ID] = true
	}
	t.TaskTableView.UpdateRowStyle()
	t.TaskTreeView.UpdateTasksStyle()
}

func (t *TTask) unselectAllTasks() {
	for _, task := range t.TasksFiltered {
		t.TasksSelected[task.ID] = false
	}
	t.TaskTableView.UpdateRowStyle()
	t.TaskTreeView.UpdateTasksStyle()
}

func (t *TTask) showTaskDescModal(name string) {
	// The table passes the displayed Name while the tree passes the ID; resolve
	// either so describe works in both views, including tasks with an explicit
	// `name:` that differs from their key.
	task, err := misc.Config.GetTaskByNameOrID(name)
	if err != nil {
		return
	}

	// Build sub-tasks info from TaskRefs
	var subTasks []misc.SubTaskInfo
	for _, ref := range task.TaskRefs {
		st := misc.SubTaskInfo{
			Name:  ref.Name,
			Desc:  ref.Desc,
			Cmd:   ref.Cmd,
			Task:  ref.Task,
			IsRef: ref.Task != "",
		}
		subTasks = append(subTasks, st)
	}

	// Also include resolved Tasks (TaskCmd)
	for _, tc := range task.Tasks {
		st := misc.SubTaskInfo{
			Name:  tc.Name,
			Desc:  tc.Desc,
			Cmd:   tc.Cmd,
			IsRef: false,
		}
		subTasks = append(subTasks, st)
	}

	description := misc.FormatTaskBlock(
		task.Name,
		task.Desc,
		task.Cmd,
		task.Local,
		task.TTY,
		task.Attach,
		task.LocalDir,
		task.RemoteDir,
		task.Shell,
		task.Envs,
		task.Target.Tags,
		subTasks,
		task.Spec.Name,
		task.Target.Name,
		task.Theme.Name,
	)
	components.OpenTextModal("task-description-modal", description, task.Name)
}

func (t *TTask) editTask(taskName string) {
	// EditTask looks up by ID, but the table passes the displayed Name; resolve
	// to the canonical ID first so editing works in both table and tree views.
	task, err := misc.Config.GetTaskByNameOrID(taskName)
	if err != nil {
		return
	}

	var editErr error
	misc.App.Suspend(func() {
		editErr = misc.Config.EditTask(task.ID)
	})
	if editErr != nil {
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

// GetSelectedTasks returns IDs of selected tasks
func (t *TTask) GetSelectedTasks() []string {
	var selected []string
	for id, isSelected := range t.TasksSelected {
		if isSelected {
			selected = append(selected, id)
		}
	}
	return selected
}

// GetSelectedTaskObjects returns the selected task objects
func (t *TTask) GetFilteredTasks() []dao.Task {
	return t.TasksFiltered
}

func (t *TTask) GetSelectedTaskObjects() []dao.Task {
	var selected []dao.Task
	for _, task := range t.Tasks {
		if t.TasksSelected[task.ID] {
			selected = append(selected, task)
		}
	}
	return selected
}
