//go:build !windows

package pages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rivo/tview"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui/misc"
	"github.com/alajmo/sake/core/tui/views"
)

const runnerTestConfig = `
servers:
  local:
    host: localhost
    local: true
    # Without auth, sake loads ~/.ssh/id_rsa, which can ask for a passphrase
    password: unused

themes:
  broken:
    text:
      header: '{{ .Nope }'
    table:
      prefix: '{{ .Nope }'

tasks:
  brackets:
    cmd: |
      echo '[ok] done'
      echo '[red]not red'
      echo '"items": ['
      echo '  {"tags": []}'

  fail:
    cmd: echo before; exit 3

  tty:
    tty: true
    # Fails the test run if it replaces the test process
    cmd: echo 'tty task ran'; exit 1

  broken-theme:
    theme: broken
    cmd: echo hello
`

// readRunnerTestConfig sets runnerTestConfig as the TUI's config, without the
// user's sake config, SSH config or SSH agent
func readRunnerTestConfig(t *testing.T) dao.Config {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "sake.yaml")
	userConfigPath := filepath.Join(dir, "user-config.yaml")
	if err := os.WriteFile(configPath, []byte(runnerTestConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userConfigPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SSH_AUTH_SOCK", "")
	if err := os.Unsetenv("SSH_AUTH_SOCK"); err != nil {
		t.Fatal(err)
	}

	config, err := dao.ReadConfig(configPath, userConfigPath, "", false)
	if err != nil {
		t.Fatal(err)
	}
	config.SSHConfigFile = nil

	previous := misc.Config
	misc.Config = &config
	t.Cleanup(func() { misc.Config = previous })

	return config
}

// runInTestView runs the task name with the TUI's default options in an output
// view, and returns the text the view shows
func runInTestView(t *testing.T, config dao.Config, name string, output string) string {
	task, err := config.GetTask(name)
	if err != nil {
		t.Fatal(err)
	}

	spec := views.TSpec{
		Output:            output,
		Strategy:          dao.DEFAULT_SPEC.Strategy,
		IgnoreErrors:      dao.DEFAULT_SPEC.IgnoreErrors,
		IgnoreUnreachable: dao.DEFAULT_SPEC.IgnoreUnreachable,
		OmitEmptyRows:     dao.DEFAULT_SPEC.OmitEmptyRows,
		OmitEmptyColumns:  dao.DEFAULT_SPEC.OmitEmptyColumns,
		AnyErrorsFatal:    dao.DEFAULT_SPEC.AnyErrorsFatal,
	}

	view := tview.NewTextView().SetDynamicColors(true)
	runInView(task, config.Servers, misc.NewThreadSafeWriter(view), spec)
	return view.GetText(true)
}

func TestRunInViewShowsOutputAsIs(t *testing.T) {
	config := readRunnerTestConfig(t)
	for _, output := range []string{"text", "table"} {
		shown := runInTestView(t, config, "brackets", output)
		for _, line := range []string{"[ok] done", "[red]not red", `{"tags": []}`} {
			if !strings.Contains(shown, line) {
				t.Errorf("output %s doesn't show %q:\n%s", output, line, shown)
			}
		}
	}
}

func TestRunInViewShowsFailedCommandOnce(t *testing.T) {
	config := readRunnerTestConfig(t)
	for _, output := range []string{"text", "table"} {
		shown := runInTestView(t, config, "fail", output)
		if !strings.Contains(shown, "before") || strings.Count(shown, "exit status 3") != 1 {
			t.Errorf("output %s doesn't show the command's output and error once:\n%s", output, shown)
		}
		if strings.Contains(shown, "Error:") {
			t.Errorf("output %s shows a run error for a failed command:\n%s", output, shown)
		}
	}
}

func TestRunInViewShowsRunErrors(t *testing.T) {
	config := readRunnerTestConfig(t)
	for _, output := range []string{"text", "table"} {
		shown := runInTestView(t, config, "broken-theme", output)
		if !strings.Contains(shown, "Error: failed to parse template") {
			t.Errorf("output %s doesn't show the run error:\n%s", output, shown)
		}
	}
}

func TestRunInViewRefusesTTY(t *testing.T) {
	config := readRunnerTestConfig(t)
	shown := runInTestView(t, config, "tty", "text")
	if !strings.Contains(shown, "Error: task tty uses tty") || strings.Contains(shown, "tty task ran") {
		t.Errorf("doesn't refuse the tty task:\n%s", shown)
	}
}
