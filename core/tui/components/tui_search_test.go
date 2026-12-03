package components

import (
	"testing"

	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/tui/misc"
)

// searchTable returns a table like the server table: a header row and a row
// per server, with their names as the views show them
func searchTable(names ...string) *tview.Table {
	table := tview.NewTable().SetFixed(1, 1).SetSelectable(true, false)
	table.SetCell(0, 0, tview.NewTableCell(misc.PadString("Server")).SetSelectable(false))
	for i, name := range names {
		table.SetCell(i+1, 0, tview.NewTableCell(misc.PadString(name)))
	}
	table.Select(1, 0)
	return table
}

// Search matches the text a cell shows, also with brackets
func TestSearchInTableBrackets(t *testing.T) {
	table := searchTable("web", "[WIP] db")
	row, col := -1, -1
	SearchInTable(table, "[wip]", &row, &col, 1)
	if selected, _ := table.GetSelection(); selected != 2 {
		t.Errorf("search selects row %d, want 2", selected)
	}
}

// Search skips the header row, also when it wraps around backwards
func TestSearchInTableSkipsHeader(t *testing.T) {
	table := searchTable("web", "db")
	row, col := 1, 0
	SearchInTable(table, "e", &row, &col, -1)
	if selected, _ := table.GetSelection(); selected != 1 {
		t.Errorf("search selects row %d, want 1", selected)
	}

	table.Select(2, 0)
	row, col = -1, -1
	SearchInTable(table, "server", &row, &col, 1)
	if selected, _ := table.GetSelection(); selected != 2 {
		t.Errorf("search for the header's text selects row %d, want 2", selected)
	}
}

// A cleared search, an empty query, keeps the selection
func TestSearchEmptyQuery(t *testing.T) {
	table := searchTable("web", "db")
	table.Select(2, 0)
	row, col := -1, -1
	SearchInTable(table, "", &row, &col, 1)
	if selected, _ := table.GetSelection(); selected != 2 {
		t.Errorf("table selects row %d, want 2", selected)
	}

	list := tview.NewList().AddItem("web", "", 0, nil).AddItem("db", "", 0, nil)
	list.SetCurrentItem(1)
	index := -1
	SearchInList(list, "", &index, 1)
	if current := list.GetCurrentItem(); current != 1 {
		t.Errorf("list selects item %d, want 1", current)
	}

	root := tview.NewTreeNode("")
	web := tview.NewTreeNode("web").SetReference("web")
	db := tview.NewTreeNode("db").SetReference("db")
	root.AddChild(web).AddChild(db)
	tree := tview.NewTreeView().SetRoot(root).SetCurrentNode(db)
	index = -1
	SearchInTree(tree, "", &index, 1)
	if current := tree.GetCurrentNode(); current != db {
		t.Errorf("tree selects %q, want db", current.GetText())
	}
}
