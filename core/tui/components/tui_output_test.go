package components

import (
	"fmt"
	"testing"

	"github.com/gdamore/tcell/v2"
)

// A message, like "No servers selected", is added after the output so far
func TestOutputWriteAdds(t *testing.T) {
	output := &TOutput{}
	output.Create()

	_, _ = output.GetWriter().Write([]byte("run output\n"))
	output.Write("[yellow]No servers selected[-]\n")

	if shown := output.Output.GetText(true); shown != "run output\nNo servers selected\n" {
		t.Errorf("output shows %q", shown)
	}
}

// The output follows new output, until the user scrolls up, and again from
// FollowEnd (a new run)
func TestOutputFollowsEnd(t *testing.T) {
	output := &TOutput{}
	output.Create()
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	output.Root.SetRect(0, 0, 40, 8)
	write := func(lines int) {
		for i := range lines {
			_, _ = fmt.Fprintf(output.Output, "line %d\n", i)
			output.Root.Draw(screen)
		}
	}

	write(30)
	if row, _ := output.Output.GetScrollOffset(); row == 0 {
		t.Error("the output doesn't follow new output")
	}

	// The user scrolls up, which stops following
	output.Output.ScrollTo(0, 0)
	write(10)
	if row, _ := output.Output.GetScrollOffset(); row != 0 {
		t.Errorf("the output scrolls away from where the user scrolled, to %d", row)
	}

	output.FollowEnd()
	write(10)
	if row, _ := output.Output.GetScrollOffset(); row == 0 {
		t.Error("the output doesn't follow new output after FollowEnd")
	}
}
