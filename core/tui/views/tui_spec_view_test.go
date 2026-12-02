package views

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
)

// The Options view shows the task's spec, keeps the options the user changes,
// and only those become flags
func TestSpecViewShowsTaskSpec(t *testing.T) {
	spec := CreateSpecView()
	// The checkboxes, in the order of the view
	ignoreErrors := spec.View.GetItem(3).(*tview.Checkbox)
	anyErrorsFatal := spec.View.GetItem(7).(*tview.Checkbox)

	taskSpec := dao.DEFAULT_SPEC
	taskSpec.Output = "json"
	taskSpec.Strategy = "free"
	taskSpec.IgnoreErrors = true
	taskSpec.AnyErrorsFatal = false
	spec.ShowSpec(taskSpec)

	if spec.Output != "table" || spec.Strategy != "free" || !spec.IgnoreErrors || spec.AnyErrorsFatal {
		t.Errorf("view shows %+v, want the task's spec", *spec)
	}
	if !ignoreErrors.IsChecked() || anyErrorsFatal.IsChecked() {
		t.Error("checkboxes don't show the task's spec")
	}
	if _, setRunFlags := spec.Flags(); *setRunFlags != (core.SetRunFlags{}) {
		t.Errorf("unchanged view sets flags %+v", *setRunFlags)
	}

	// The user unchecks Ignore Errors
	ignoreErrors.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), func(tview.Primitive) {})
	if spec.IgnoreErrors || !spec.Changed.IgnoreErrors {
		t.Errorf("unchecking Ignore Errors gives %v, changed %v", spec.IgnoreErrors, spec.Changed.IgnoreErrors)
	}

	// Another task's spec, which ignores errors too
	otherSpec := dao.DEFAULT_SPEC
	otherSpec.IgnoreErrors = true
	spec.ShowSpec(otherSpec)
	if spec.IgnoreErrors || ignoreErrors.IsChecked() {
		t.Error("view doesn't keep Ignore Errors unchecked")
	}
	if spec.Output != "text" || !spec.AnyErrorsFatal || !anyErrorsFatal.IsChecked() {
		t.Errorf("view shows %+v, want the other task's spec for the unchanged options", *spec)
	}

	runFlags, setRunFlags := spec.Flags()
	if *setRunFlags != (core.SetRunFlags{IgnoreErrors: true}) || runFlags.IgnoreErrors || runFlags.Output != "" || runFlags.Strategy != "" {
		t.Errorf("flags are %+v, %+v, want only Ignore Errors off", *runFlags, *setRunFlags)
	}
}

// A spec without a strategy, which runs linear, is shown as linear
func TestSpecViewShowsDefaultStrategy(t *testing.T) {
	spec := CreateSpecView()
	strategy := spec.View.GetItem(1).(*tview.TextView)

	spec.ShowSpec(dao.Spec{Output: "table"})
	if shown := strategy.GetText(true); spec.Strategy != "linear" || shown != " Strategy: linear " {
		t.Errorf("view shows strategy %q as %q, want linear", spec.Strategy, shown)
	}
}

// A spec with output none is shown as none
func TestSpecViewShowsOutputNone(t *testing.T) {
	spec := CreateSpecView()
	output := spec.View.GetItem(0).(*tview.TextView)

	spec.ShowSpec(dao.Spec{Output: "none"})
	if shown := output.GetText(true); spec.Output != "none" || shown != " Output: none " {
		t.Errorf("view shows output %q as %q, want none", spec.Output, shown)
	}
}

// An option changed and changed back is the spec's again: it doesn't
// override the task's spec (Any Errors Fatal off would set
// max_fail_percentage to 100)
func TestSpecViewChangedBack(t *testing.T) {
	spec := CreateSpecView()
	output := spec.View.GetItem(0).(*tview.TextView)
	anyErrorsFatal := spec.View.GetItem(7).(*tview.Checkbox)
	spec.ShowSpec(dao.Spec{Output: "text", AnyErrorsFatal: false, MaxFailPercentage: 30})

	toggle := func(p tview.Primitive) {
		p.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), func(tview.Primitive) {})
	}
	toggle(anyErrorsFatal)
	if !spec.Changed.AnyErrorsFatal {
		t.Fatal("checking Any Errors Fatal isn't a change")
	}
	toggle(anyErrorsFatal)
	// text, table, none, text
	for range 3 {
		output.GetInputCapture()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	}

	if spec.Changed != (TSpecOptions{}) {
		t.Errorf("options changed back are still changed: %+v", spec.Changed)
	}
	if _, setRunFlags := spec.Flags(); *setRunFlags != (core.SetRunFlags{}) {
		t.Errorf("options changed back set flags %+v", *setRunFlags)
	}
}
