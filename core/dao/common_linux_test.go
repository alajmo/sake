package dao

import (
	"context"
	"strings"
	"testing"

	"github.com/alajmo/sake/core"
)

// With core.NoTerminal, $(...) env and password values run in a session of
// their own, without sake's terminal
func TestEvaluateNoTerminal(t *testing.T) {
	core.NoTerminal = true
	t.Cleanup(func() { core.NoTerminal = false })
	inSession := `$([ "$(ps -o sid= -p $$ | tr -d ' ')" = "$$" ] && echo own || echo shared)`

	envs, err := EvaluateEnv([]string{"SESSION=" + inSession})
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 1 || strings.TrimSpace(envs[0]) != "SESSION=own" {
		t.Errorf("env value runs in %v, want its own session", envs)
	}

	password, err := EvaluatePasswordContext(context.Background(), inSession)
	if err != nil {
		t.Fatal(err)
	}
	if password != "own" {
		t.Errorf("password value runs in session %q, want its own", password)
	}
}
