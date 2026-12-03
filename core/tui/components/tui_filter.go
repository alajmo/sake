package components

import (
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/tui/misc"
)

func CreateFilter() *tview.InputField {
	filter := tview.NewInputField().
		SetLabel("").
		SetLabelStyle(misc.STYLE_FILTER_LABEL.Style).
		SetFieldStyle(misc.STYLE_FILTER_TEXT.Style)

	return filter
}

func ShowFilter(filter *tview.InputField, text string) {
	filter.SetLabel(misc.Colorize("Filter:", misc.STYLE_FILTER_LABEL.FgStr, misc.STYLE_FILTER_LABEL.BgStr, "-"))
	filter.SetText(text)
	misc.App.SetFocus(filter)
}

func CloseFilter(filter *tview.InputField) {
	filter.SetLabel("")
	filter.SetText("")
}

// InitFilter shows text, the pane's filter, in filter when the pane gets focus
func InitFilter(filter *tview.InputField, text string) {
	if text != "" {
		filter.SetLabel(" Filter: ")
	} else {
		filter.SetLabel("")
	}

	// Setting the same text filters again, which moves the cursor to the first row
	if filter.GetText() != text {
		filter.SetText(text)
	}
}
