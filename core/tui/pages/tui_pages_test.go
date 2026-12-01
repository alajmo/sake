package pages

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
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
		"run":     CreateRunPage(tasks, servers, nil),
		"exec":    CreateExecPage(servers, nil),
		"servers": CreateServersPage(servers, nil),
		"tasks":   CreateTasksPage(tasks),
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
