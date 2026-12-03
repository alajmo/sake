package views

import (
	"slices"
	"strings"
	"testing"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui/misc"
)

// Tasks as the config gives them: TaskRefs is the task's `tasks:` list,
// Tasks the commands it resolves to
var subTaskTestTasks = []dao.Task{
	{
		ID: "only-cmd", Name: "only-cmd", Cmd: "echo only",
		Tasks: []dao.TaskCmd{{ID: "only-cmd", Name: "only-cmd", Cmd: "echo only"}},
	},
	{
		ID: "inline", Name: "inline",
		TaskRefs: []dao.TaskRef{{Name: "one", Desc: "first", Cmd: "echo one"}, {Cmd: "echo two"}},
		Tasks:    []dao.TaskCmd{{Name: "one", Desc: "first", Cmd: "echo one"}, {Cmd: "echo two"}},
	},
	{
		ID: "ref", Name: "ref",
		TaskRefs: []dao.TaskRef{{Task: "only-cmd"}, {Name: "named-ref", Task: "inline"}},
		Tasks: []dao.TaskCmd{
			{ID: "only-cmd", Name: "only-cmd", Cmd: "echo only"},
			{Name: "one", Desc: "first", Cmd: "echo one"},
			{Cmd: "echo two"},
		},
	},
}

// The describe modal and the tree list each entry of a task's `tasks:` list
// once, and a task with cmd its command
func TestTaskSubTasksShownOnce(t *testing.T) {
	describe := map[string][]string{
		"only-cmd": {"cmd:", "echo only"},
		"inline":   {"tasks:", "- one: first", "- cmd"},
		"ref":      {"tasks:", "- task: only-cmd", "- named-ref: task: inline"},
	}
	tree := map[string][]string{
		"only-cmd": {"only-cmd"},
		"inline":   {"one", "cmd"},
		"ref":      {"only-cmd", "inline"},
	}

	for _, task := range subTaskTestTasks {
		var lines []string
		for _, line := range strings.Split(misc.ShownText(TaskDescription(task)), "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "name:") &&
				!strings.HasPrefix(line, "local:") && !strings.HasPrefix(line, "tty:") && !strings.HasPrefix(line, "attach:") {
				lines = append(lines, line)
			}
		}
		if !slices.Equal(lines, describe[task.ID]) {
			t.Errorf("describe of %s shows %q, want %q", task.ID, lines, describe[task.ID])
		}
	}

	data := CreateTasksData(subTaskTestTasks, []string{"Task"}, 1, true, true, true)
	for _, node := range data.getTreeHierarchy() {
		var children []string
		for _, child := range *node.Children {
			children = append(children, child.DisplayName)
		}
		if !slices.Equal(children, tree[node.ID]) {
			t.Errorf("tree shows %s with %q, want %q", node.ID, children, tree[node.ID])
		}
	}
}

// The task table shows the task's ID, which `sake run` takes, and its name
func TestTaskTableShowsID(t *testing.T) {
	data := CreateTasksData([]dao.Task{{ID: "deploy", Name: "Deploy app"}}, []string{"Task", "Name"}, 1, true, true, true)
	if rows, _ := data.getTableRows(); !slices.Equal(rows[0], []string{"deploy", "Deploy app"}) {
		t.Errorf("task row is %q, want [deploy Deploy app]", rows[0])
	}
}
