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
	table.SetCell(0, 0, tview.NewTableCell(misc.PadString("Server")))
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
