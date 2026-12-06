package views

import (
	"cmp"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
)

// TSpec holds the run options of the Options view. The view shows the spec of
// the task to run (see ShowSpec), and the options changed in it override the
// task's spec, as flags do with `sake run` (see Flags).
type TSpec struct {
	View  *tview.Flex
	items []*tview.Box

	// Options, as shown
	Output            string
	Strategy          string
	ClearBeforeRun    bool
	IgnoreErrors      bool
	IgnoreUnreachable bool
	OmitEmptyRows     bool
	OmitEmptyColumns  bool
	AnyErrorsFatal    bool

	// The options changed in the view: different from the spec shown when the
	// user changed them
	Changed TSpecOptions
	// The spec shown last, with the values the view shows for it
	shown dao.Spec

	// Shows the options in the controls
	refresh func()
	// Set while refresh sets the controls, which isn't a change
	refreshing bool
}

// TSpecOptions has a field for each option of the Options view that applies
// to the task's spec
type TSpecOptions struct {
	Output            bool
	Strategy          bool
	IgnoreErrors      bool
	IgnoreUnreachable bool
	OmitEmptyRows     bool
	OmitEmptyColumns  bool
	AnyErrorsFatal    bool
}

// ViewOutput returns the output the TUI shows for a spec's output: a table
// for the outputs `sake run` prints in a table, none for none (only errors),
// else text
func ViewOutput(output string) string {
	switch output {
	case "table", "table-1", "table-2", "table-3", "table-4", "html", "markdown", "json", "csv":
		return "table"
	case "none":
		return "none"
	default:
		return "text"
	}
}

// DefaultSpec returns the spec named default, which `sake exec` uses
func DefaultSpec() dao.Spec {
	if misc.Config != nil {
		if spec, err := misc.Config.GetSpec("default"); err == nil {
			return *spec
		}
	}
	return dao.DEFAULT_SPEC
}

// DefaultTheme returns the theme named default, which `sake exec` uses
func DefaultTheme() dao.Theme {
	if misc.Config != nil {
		if theme, err := misc.Config.GetTheme("default"); err == nil {
			return *theme
		}
	}
	return dao.DEFAULT_THEME
}

// ShowSpec shows the options of taskSpec, the spec of the task to run, except
// the options changed in the view
func (spec *TSpec) ShowSpec(taskSpec dao.Spec) {
	spec.shown = taskSpec
	spec.shown.Output = ViewOutput(taskSpec.Output)
	// A spec without a strategy runs linear
	spec.shown.Strategy = cmp.Or(taskSpec.Strategy, "linear")

	if !spec.Changed.Output {
		spec.Output = spec.shown.Output
	}
	if !spec.Changed.Strategy {
		spec.Strategy = spec.shown.Strategy
	}
	if !spec.Changed.IgnoreErrors {
		spec.IgnoreErrors = taskSpec.IgnoreErrors
	}
	if !spec.Changed.IgnoreUnreachable {
		spec.IgnoreUnreachable = taskSpec.IgnoreUnreachable
	}
	if !spec.Changed.OmitEmptyRows {
		spec.OmitEmptyRows = taskSpec.OmitEmptyRows
	}
	if !spec.Changed.OmitEmptyColumns {
		spec.OmitEmptyColumns = taskSpec.OmitEmptyColumns
	}
	if !spec.Changed.AnyErrorsFatal {
		spec.AnyErrorsFatal = taskSpec.AnyErrorsFatal
	}

	spec.refreshControls()
}

// Restore keeps the options of old, this view before a reload
func (spec *TSpec) Restore(old *TSpec) {
	spec.Output = old.Output
	spec.Strategy = old.Strategy
	spec.ClearBeforeRun = old.ClearBeforeRun
	spec.IgnoreErrors = old.IgnoreErrors
	spec.IgnoreUnreachable = old.IgnoreUnreachable
	spec.OmitEmptyRows = old.OmitEmptyRows
	spec.OmitEmptyColumns = old.OmitEmptyColumns
	spec.AnyErrorsFatal = old.AnyErrorsFatal
	spec.Changed = old.Changed
	spec.shown = old.shown
	spec.refreshControls()
}

// refreshControls shows the options in the controls, which isn't a change
func (spec *TSpec) refreshControls() {
	if spec.refresh == nil {
		return
	}
	spec.refreshing = true
	spec.refresh()
	spec.refreshing = false
}

// Flags returns the run flags of the options changed in the view, which
// override the task's spec in run.ParseTask
func (spec TSpec) Flags() (*core.RunFlags, *core.SetRunFlags) {
	runFlags := &core.RunFlags{}
	setRunFlags := &core.SetRunFlags{}

	if spec.Changed.Output {
		runFlags.Output = spec.Output
	}
	if spec.Changed.Strategy {
		runFlags.Strategy = spec.Strategy
	}
	if spec.Changed.IgnoreErrors {
		runFlags.IgnoreErrors = spec.IgnoreErrors
		setRunFlags.IgnoreErrors = true
	}
	if spec.Changed.IgnoreUnreachable {
		runFlags.IgnoreUnreachable = spec.IgnoreUnreachable
		setRunFlags.IgnoreUnreachable = true
	}
	if spec.Changed.OmitEmptyRows {
		runFlags.OmitEmptyRows = spec.OmitEmptyRows
		setRunFlags.OmitEmptyRows = true
	}
	if spec.Changed.OmitEmptyColumns {
		runFlags.OmitEmptyColumns = spec.OmitEmptyColumns
		setRunFlags.OmitEmptyColumns = true
	}
	if spec.Changed.AnyErrorsFatal {
		runFlags.AnyErrorsFatal = spec.AnyErrorsFatal
		setRunFlags.AnyErrorsFatal = true
	}

	return runFlags, setRunFlags
}

// CreateSpecView creates the options view with all spec options
func CreateSpecView() *TSpec {
	spec := &TSpec{}
	spec.ShowSpec(DefaultSpec())

	view := tview.NewFlex().SetDirection(tview.FlexRow)
	view.SetBorder(false).SetBorderPadding(0, 0, 0, 0)
	view.SetBackgroundColor(misc.STYLE_DEFAULT.Bg)
	spec.View = view

	// Output type toggle (text/table)
	outputType := &components.TToggleThree{
		Value:    &spec.Output,
		Option1:  "text",
		Option2:  "table",
		Option3:  "none",
		Label1:   " Output: text ",
		Label2:   " Output: table ",
		Label3:   " Output: none ",
		OnChange: func() { spec.Changed.Output = spec.Output != spec.shown.Output },
	}
	outputType.Create()

	// Strategy toggle (linear/free/host_pinned)
	strategyType := &components.TToggleThree{
		Value:    &spec.Strategy,
		Option1:  "linear",
		Option2:  "free",
		Option3:  "host_pinned",
		Label1:   " Strategy: linear ",
		Label2:   " Strategy: free ",
		Label3:   " Strategy: host_pinned ",
		OnChange: func() { spec.Changed.Strategy = spec.Strategy != spec.shown.Strategy },
	}
	strategyType.Create()

	// Checkboxes. Clear Before Run is the TUI's, not the task's.
	clearBeforeRun := spec.AddCheckbox("Clear Before Run", &spec.ClearBeforeRun, nil, nil)
	ignoreErrors := spec.AddCheckbox("Ignore Errors", &spec.IgnoreErrors, &spec.Changed.IgnoreErrors, &spec.shown.IgnoreErrors)
	ignoreUnreachable := spec.AddCheckbox("Ignore Unreachable", &spec.IgnoreUnreachable, &spec.Changed.IgnoreUnreachable, &spec.shown.IgnoreUnreachable)
	omitEmptyRows := spec.AddCheckbox("Omit Empty Rows", &spec.OmitEmptyRows, &spec.Changed.OmitEmptyRows, &spec.shown.OmitEmptyRows)
	omitEmptyColumns := spec.AddCheckbox("Omit Empty Columns", &spec.OmitEmptyColumns, &spec.Changed.OmitEmptyColumns, &spec.shown.OmitEmptyColumns)
	anyErrorsFatal := spec.AddCheckbox("Any Errors Fatal", &spec.AnyErrorsFatal, &spec.Changed.AnyErrorsFatal, &spec.shown.AnyErrorsFatal)

	spec.refresh = func() {
		outputType.Refresh()
		strategyType.Refresh()
		clearBeforeRun.SetChecked(spec.ClearBeforeRun)
		ignoreErrors.SetChecked(spec.IgnoreErrors)
		ignoreUnreachable.SetChecked(spec.IgnoreUnreachable)
		omitEmptyRows.SetChecked(spec.OmitEmptyRows)
		omitEmptyColumns.SetChecked(spec.OmitEmptyColumns)
		anyErrorsFatal.SetChecked(spec.AnyErrorsFatal)
	}

	// Add items to view
	view.AddItem(outputType.TextView, 1, 0, false)
	view.AddItem(strategyType.TextView, 1, 0, false)
	view.AddItem(clearBeforeRun, 1, 0, false)
	view.AddItem(ignoreErrors, 1, 0, false)
	view.AddItem(ignoreUnreachable, 1, 0, false)
	view.AddItem(omitEmptyRows, 1, 0, false)
	view.AddItem(omitEmptyColumns, 1, 0, false)
	view.AddItem(anyErrorsFatal, 1, 0, false)

	focusItems := []*tview.Box{
		outputType.TextView.Box,
		strategyType.TextView.Box,
		clearBeforeRun.Box,
		ignoreErrors.Box,
		ignoreUnreachable.Box,
		omitEmptyRows.Box,
		omitEmptyColumns.Box,
		anyErrorsFatal.Box,
	}

	// Input handling for navigation
	currentFocus := 0
	view.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyDown:
			if currentFocus < (len(focusItems) - 1) {
				currentFocus += 1
				misc.App.SetFocus(focusItems[currentFocus])
			}
			return nil
		case tcell.KeyUp:
			if currentFocus > 0 {
				currentFocus -= 1
				misc.App.SetFocus(focusItems[currentFocus])
			}
			return nil
		case tcell.KeyRune:
			switch event.Rune() {
			case 'g': // top
				currentFocus = 0
				misc.App.SetFocus(focusItems[currentFocus])
				return nil
			case 'G': // bottom
				currentFocus = len(focusItems) - 1
				misc.App.SetFocus(focusItems[currentFocus])
				return nil
			case 'j': // down
				if currentFocus < (len(focusItems) - 1) {
					currentFocus += 1
					misc.App.SetFocus(focusItems[currentFocus])
				}
				return nil
			case 'k': // up
				if currentFocus > 0 {
					currentFocus -= 1
					misc.App.SetFocus(focusItems[currentFocus])
				}
				return nil
			}
		}

		return event
	})

	view.SetFocusFunc(func() {
		currentFocus = 0
		misc.App.SetFocus(outputType.TextView)
	})

	return spec
}

// AddCheckbox adds a checkbox for checked to the spec view. When the user
// changes it, changed is set to whether checked differs from shown, the
// shown spec's value [changed and shown are optional]
func (spec *TSpec) AddCheckbox(title string, checked *bool, changed *bool, shown *bool) *tview.Checkbox {
	onFocus := func() {}
	onBlur := func() {}
	onChange := func() {
		if changed != nil && !spec.refreshing {
			*changed = *checked != *shown
		}
	}

	checkbox := components.Checkbox(title, checked, onFocus, onBlur, onChange)
	spec.items = append(spec.items, checkbox.Box)
	return checkbox
}
