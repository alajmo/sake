package components

import "testing"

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
