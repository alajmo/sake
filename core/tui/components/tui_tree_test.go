package components

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/tui/misc"
)

// With no node to act on, as when the filter hides every task, the keys that
// act on the current node do nothing
func TestTreeKeysWithoutCurrentNode(t *testing.T) {
	previous := misc.Pages
	misc.Pages = tview.NewPages()
	t.Cleanup(func() { misc.Pages = previous })

	tree := &TTree{SelectEnabled: true, FilterValue: new(string)}
	tree.Create()
	tree.UpdateTasks([]TNode{{ID: "hidden", DisplayName: "hidden", Type: "task"}})
	tree.FocusFirst()
	tree.UpdateTasks(nil)

	// Drawing drops the current node, as there's none left to select
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	tree.Tree.SetRect(0, 0, 40, 10)
	tree.Tree.Draw(screen)
	if tree.Tree.GetCurrentNode() != nil {
		t.Fatal("the tree still has a current node")
	}

	var calls []string
	tree.ToggleSelectNode = func(id string) { calls = append(calls, "select "+id) }
	tree.EditNode = func(id string) { calls = append(calls, "edit "+id) }
	tree.DescribeNode = func(id string) { calls = append(calls, "describe "+id) }
	tree.SSHNode = func(id string) { calls = append(calls, "ssh "+id) }

	capture := tree.Tree.GetInputCapture()
	capture(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	for _, key := range []rune{' ', 'o', 'd', 'S'} {
		capture(tcell.NewEventKey(tcell.KeyRune, key, tcell.ModNone))
	}
	if len(calls) > 0 {
		t.Errorf("keys acted on a node: %v", calls)
	}
}
