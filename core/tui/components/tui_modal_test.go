package components

import (
	"strings"
	"testing"

	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/tui/misc"
)

// Modals are sized to the TUI's screen, not to stdin, which can be a file
func TestTextModalSizeFromScreen(t *testing.T) {
	previous := misc.Pages
	misc.Pages = tview.NewPages()
	misc.Pages.SetRect(0, 0, 200, 60)
	t.Cleanup(func() { misc.Pages = previous })

	_, height := getTextModalSize(strings.Repeat("line\n", 50))
	if height != 55 {
		t.Errorf("modal for 50 lines on a 60 row screen is %d rows, want 55", height)
	}
}
