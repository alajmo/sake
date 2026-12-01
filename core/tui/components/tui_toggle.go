package components

import (
	"github.com/alajmo/sake/core/tui/misc"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// TToggleText is a toggle component that switches between two text options
type TToggleText struct {
	Value    *string
	Option1  string
	Option2  string
	Label1   string
	Label2   string
	TextView *tview.TextView

	// Called after the user toggles the value [optional]
	OnChange func()
}

// Refresh shows Value, after it's changed elsewhere
func (t *TToggleText) Refresh() {
	if *t.Value == t.Option1 {
		t.TextView.SetText(t.Label1)
	} else {
		t.TextView.SetText(t.Label2)
	}
}

// Create initializes the toggle text view
func (t *TToggleText) Create() {
	textview := tview.NewTextView()
	textview.SetTitle("")
	t.TextView = textview
	t.Refresh()
	textview.SetSize(1, 22)
	textview.SetBorder(false)
	textview.SetBorderPadding(0, 0, 0, 0)
	textview.SetBackgroundColor(misc.STYLE_ITEM.Bg)

	toggleOutput := func() {
		if *t.Value == t.Option1 {
			*t.Value = t.Option2
			textview.SetText(t.Label2)
		} else {
			*t.Value = t.Option1
			textview.SetText(t.Label1)
		}
		if t.OnChange != nil {
			t.OnChange()
		}
	}

	textview.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyEnter:
			toggleOutput()
			return nil
		case tcell.KeyRune:
			switch event.Rune() {
			case ' ': // space
				toggleOutput()
				return nil
			}
		}

		return event
	})

	textview.SetFocusFunc(func() {
		textview.SetTextColor(misc.STYLE_ITEM_FOCUSED.Fg)
		textview.SetBackgroundColor(misc.STYLE_ITEM_FOCUSED.Bg)
	})

	textview.SetBlurFunc(func() {
		textview.SetTextColor(misc.STYLE_ITEM.Fg)
		textview.SetBackgroundColor(misc.STYLE_ITEM.Bg)
	})

}

// TToggleThree is a toggle component that cycles through three options
type TToggleThree struct {
	Value    *string
	Option1  string
	Option2  string
	Option3  string
	Label1   string
	Label2   string
	Label3   string
	TextView *tview.TextView

	// Called after the user changes the value [optional]
	OnChange func()
}

// Refresh shows Value, after it's changed elsewhere
func (t *TToggleThree) Refresh() {
	switch *t.Value {
	case t.Option1:
		t.TextView.SetText(t.Label1)
	case t.Option2:
		t.TextView.SetText(t.Label2)
	default:
		t.TextView.SetText(t.Label3)
	}
}

// Create initializes the toggle three view
func (t *TToggleThree) Create() {
	textview := tview.NewTextView()
	textview.SetTitle("")
	t.TextView = textview
	t.Refresh()
	textview.SetSize(1, 22)
	textview.SetBorder(false)
	textview.SetBorderPadding(0, 0, 0, 0)
	textview.SetBackgroundColor(misc.STYLE_ITEM.Bg)

	toggleOutput := func() {
		switch *t.Value {
		case t.Option1:
			*t.Value = t.Option2
			textview.SetText(t.Label2)
		case t.Option2:
			*t.Value = t.Option3
			textview.SetText(t.Label3)
		default:
			*t.Value = t.Option1
			textview.SetText(t.Label1)
		}
		if t.OnChange != nil {
			t.OnChange()
		}
	}

	textview.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyEnter:
			toggleOutput()
			return nil
		case tcell.KeyRune:
			switch event.Rune() {
			case ' ': // space
				toggleOutput()
				return nil
			}
		}

		return event
	})

	textview.SetFocusFunc(func() {
		textview.SetTextColor(misc.STYLE_ITEM_FOCUSED.Fg)
		textview.SetBackgroundColor(misc.STYLE_ITEM_FOCUSED.Bg)
	})

	textview.SetBlurFunc(func() {
		textview.SetTextColor(misc.STYLE_ITEM.Fg)
		textview.SetBackgroundColor(misc.STYLE_ITEM.Bg)
	})

}
