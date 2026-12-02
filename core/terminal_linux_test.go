package core

import (
	"path/filepath"
	"slices"
	"testing"
)

// inSession prints "own" if the shell is in a session of its own, else
// "shared"
const inSession = `[ "$(ps -o sid= -p $$ | tr -d ' ')" = "$$" ] && echo own || echo shared`

// With NoTerminal, an inventory script runs in a session of its own, without
// sake's terminal
func TestInventoryNoTerminal(t *testing.T) {
	t.Cleanup(func() { NoTerminal = false })
	context := filepath.Join(t.TempDir(), "sake.yaml")

	for noTerminal, want := range map[bool]string{false: "shared", true: "own"} {
		NoTerminal = noTerminal
		hosts, err := EvaluateInventory("bash -c", context, inSession, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(hosts, []string{want}) {
			t.Errorf("with NoTerminal %v the script's session is %v, want %s", noTerminal, hosts, want)
		}
	}
}
