//go:build !windows

package pages

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rivo/tview"
	"github.com/rivo/uniseg"

	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/run"
	"github.com/alajmo/sake/core/tui/misc"
	"github.com/alajmo/sake/core/tui/views"
)

const runnerTestConfig = `
env:
  WHICH: loaded

# Without auth, sake reads the user's ~/.ssh/id_rsa
servers:
  local:
    host: localhost
    local: true
    password: unused

  quiet:
    host: quiet
    local: true
    password: unused

  loud:
    host: loud
    local: true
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

  stepped:
    spec:
      step: true
    env:
      MARK: $(touch "$MARK_FILE")
    # Fails the test run if it runs
    cmd: echo 'stepped task ran'; exit 1

  confirmed:
    spec:
      confirm: true
    cmd: echo 'confirmed task ran'; exit 1

  colored:
    cmd: printf '\033[31mcolored output\033[0m\n'

  no-color:
    env:
      NO_COLOR: 1
    cmd: printf '\033[31mcolored output\033[0m\n'

  attached:
    attach: true
    cmd: echo 'attached task ran'

  tty:
    tty: true
    # Fails the test run if it replaces the test process
    cmd: echo 'tty task ran'; exit 1

  broken-theme:
    theme: broken
    cmd: echo hello

  table-spec:
    spec:
      output: table
    cmd: echo hello

  quiet-fail:
    tasks:
      - name: quiet-ok
        cmd: "true"
      - name: loud-fail
        cmd: if [ "$S_NAME" = loud ]; then echo x; exit 1; fi

  hidden:
    spec:
      output: none
    cmd: echo 'secret token'

  fatal:
    tasks:
      - cmd: if [ "$S_NAME" = quiet ]; then exit 1; fi
      - cmd: echo "second on $S_NAME"

  sparse:
    tasks:
      - name: out
        cmd: if [ "$S_NAME" = loud ]; then echo "out on $S_NAME"; fi
      - name: silent
        cmd: "true"

  env:
    env:
      VALUE: $(cat "$VALUE_FILE")
    cmd: echo "value $VALUE"

  which-config:
    cmd: echo "config $WHICH"

  long:
    cmd: sleep 30 & echo $! > "$PID_FILE"; wait

  slow-env:
    env:
      SLOW: $(sleep 30)
    cmd: echo 'slow-env ran'

  reverse:
    spec:
      order: reverse_inventory
      # One server at a time, in order
      forks: 1
    cmd: echo "order $S_NAME"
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

// runInTestView runs the task name on the servers (by default local) with the
// options of spec in an output view, and returns the text the view shows
func runInTestView(t *testing.T, config dao.Config, name string, spec views.TSpec, serverNames ...string) string {
	task, err := config.GetTask(name)
	if err != nil {
		t.Fatal(err)
	}

	if len(serverNames) == 0 {
		serverNames = []string{"local"}
	}
	var servers []dao.Server
	for _, serverName := range serverNames {
		server, err := config.GetServer(serverName)
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, *server)
	}

	view := tview.NewTextView().SetDynamicColors(true)
	// The tests check what the view shows, errors included
	_ = runInView(&config, nil, task, servers, misc.NewThreadSafeWriter(view), spec)
	return view.GetText(true)
}

// withOutput returns the options with output changed in the Options view
func withOutput(output string) views.TSpec {
	return views.TSpec{Output: output, Changed: views.TSpecOptions{Output: true}}
}

func TestRunInViewShowsOutputAsIs(t *testing.T) {
	config := readRunnerTestConfig(t)
	for _, output := range []string{"text", "table"} {
		shown := runInTestView(t, config, "brackets", withOutput(output))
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
		shown := runInTestView(t, config, "fail", withOutput(output))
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
		shown := runInTestView(t, config, "broken-theme", withOutput(output))
		if !strings.Contains(shown, "Error: failed to parse template") {
			t.Errorf("output %s doesn't show the run error:\n%s", output, shown)
		}
	}
}

func TestRunInViewRefusesTTY(t *testing.T) {
	config := readRunnerTestConfig(t)
	shown := runInTestView(t, config, "tty", withOutput("text"))
	if !strings.Contains(shown, "Error: task tty uses tty") || strings.Contains(shown, "tty task ran") {
		t.Errorf("doesn't refuse the tty task:\n%s", shown)
	}
}

// A table separator, which text output doesn't have
const tableSeparator = "-----"

// A task runs with its own spec, unless an option is changed in the Options view
func TestRunInViewUsesTaskSpec(t *testing.T) {
	config := readRunnerTestConfig(t)

	// The view shows text, but it's not changed
	unchanged := views.TSpec{Output: "text"}
	if shown := runInTestView(t, config, "table-spec", unchanged); !strings.Contains(shown, tableSeparator) {
		t.Errorf("task with output table isn't shown as a table:\n%s", shown)
	}
	if shown := runInTestView(t, config, "table-spec", withOutput("text")); strings.Contains(shown, tableSeparator) {
		t.Errorf("task with output changed to text is shown as a table:\n%s", shown)
	}
}

// Any Errors Fatal, which the default spec sets, stops the other servers after
// a command fails on one, and unchecking it lets them go on
func TestRunInViewAnyErrorsFatal(t *testing.T) {
	config := readRunnerTestConfig(t)
	notFatal := views.TSpec{AnyErrorsFatal: false, Changed: views.TSpecOptions{AnyErrorsFatal: true}}

	if shown := runInTestView(t, config, "fatal", views.TSpec{}, "quiet", "loud"); strings.Contains(shown, "second on loud") {
		t.Errorf("loud runs its second command with Any Errors Fatal:\n%s", shown)
	}
	if shown := runInTestView(t, config, "fatal", notFatal, "quiet", "loud"); !strings.Contains(shown, "second on loud") {
		t.Errorf("loud doesn't run its second command without Any Errors Fatal:\n%s", shown)
	}
}

// Omit Empty Rows and Omit Empty Columns leave out the server and command
// with no output
func TestRunInViewOmitEmpty(t *testing.T) {
	config := readRunnerTestConfig(t)
	omit := views.TSpec{
		Output:           "table",
		OmitEmptyRows:    true,
		OmitEmptyColumns: true,
		Changed:          views.TSpecOptions{Output: true, OmitEmptyRows: true, OmitEmptyColumns: true},
	}

	shown := runInTestView(t, config, "sparse", withOutput("table"), "quiet", "loud")
	if !strings.Contains(shown, "quiet") || !strings.Contains(shown, "silent") {
		t.Errorf("table without omit options leaves out quiet or silent:\n%s", shown)
	}

	shown = runInTestView(t, config, "sparse", omit, "quiet", "loud")
	if !strings.Contains(shown, "out on loud") || strings.Contains(shown, "quiet") || strings.Contains(shown, "silent") {
		t.Errorf("table with omit options shows quiet or silent, or not loud's output:\n%s", shown)
	}
}

// $(...) in env is evaluated on each run
func TestRunInViewEvaluatesEnvEachRun(t *testing.T) {
	config := readRunnerTestConfig(t)
	valueFile := filepath.Join(t.TempDir(), "value")
	t.Setenv("VALUE_FILE", valueFile)

	for _, value := range []string{"one", "two"} {
		if err := os.WriteFile(valueFile, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
		if shown := runInTestView(t, config, "env", views.TSpec{}); !strings.Contains(shown, "value "+value) {
			t.Errorf("run doesn't show value %s:\n%s", value, shown)
		}
	}
}

// runTasksInTestView runs the tasks taskNames on the servers (by default
// local), as Ctrl-R on the Run page does, and returns the text the view shows
func runTasksInTestView(t *testing.T, config dao.Config, taskNames []string, serverNames ...string) string {
	var tasks []dao.Task
	for _, name := range taskNames {
		task, err := config.GetTask(name)
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, *task)
	}

	if len(serverNames) == 0 {
		serverNames = []string{"local"}
	}
	var servers []dao.Server
	for _, name := range serverNames {
		server, err := config.GetServer(name)
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, *server)
	}

	view := tview.NewTextView().SetDynamicColors(true)
	runTasksInView(&config, nil, tasks, servers, misc.NewThreadSafeWriter(view), views.TSpec{})
	return view.GetText(true)
}

// Like `sake run`, a run of several tasks stops at the first that fails
func TestRunTasksInViewStopsAtFailure(t *testing.T) {
	config := readRunnerTestConfig(t)

	shown := runTasksInTestView(t, config, []string{"fail", "brackets", "table-spec"})
	if !strings.Contains(shown, "before") || strings.Contains(shown, "[ok] done") {
		t.Errorf("tasks after the failed one run:\n%s", shown)
	}
	if !strings.Contains(shown, "these tasks didn't run: brackets, table-spec") {
		t.Errorf("output doesn't say which tasks didn't run:\n%s", shown)
	}

	shown = runTasksInTestView(t, config, []string{"brackets", "fail"})
	if !strings.Contains(shown, "[ok] done") || !strings.Contains(shown, "before") || strings.Contains(shown, "didn't run") {
		t.Errorf("tasks don't all run:\n%s", shown)
	}
}

// Each task of a run gets the servers in its own order, not the order the
// task before left them in
func TestRunTasksInViewServerOrder(t *testing.T) {
	config := readRunnerTestConfig(t)

	shown := runTasksInTestView(t, config, []string{"reverse", "reverse"}, "quiet", "loud")
	var order []string
	for _, line := range strings.Split(shown, "\n") {
		if _, name, found := strings.Cut(line, "order "); found {
			order = append(order, name)
		}
	}
	if want := []string{"loud", "quiet", "loud", "quiet"}; !slices.Equal(order, want) {
		t.Errorf("servers run in order %v, want %v:\n%s", order, want, shown)
	}
}

// A run uses the config it started with, also when a reload replaces the
// TUI's config while it goes on
func TestRunTasksInViewUsesRunConfig(t *testing.T) {
	config := readRunnerTestConfig(t)
	reloaded := config
	reloaded.Envs = []string{"WHICH=reloaded"}
	misc.Config = &reloaded

	if shown := runTasksInTestView(t, config, []string{"which-config"}); !strings.Contains(shown, "config loaded") {
		t.Errorf("run doesn't use its config:\n%s", shown)
	}
}

// Table columns line up with colored output, and a cut colored cell doesn't
// color the rest of the table
func TestWriteTableOutputColors(t *testing.T) {
	data := dao.TableOutput{
		Headers: []string{"server", "out", "next"},
		Rows: []dao.Row{
			{Columns: []string{"a", "\x1b[31mred\x1b[0m", "x"}},
			{Columns: []string{"b", "plain", "y"}},
			{Columns: []string{"c", "\x1b[32m" + strings.Repeat("g", 70), "z"}},
			{Columns: []string{"d", "after", "w"}},
		},
	}
	view := tview.NewTextView().SetDynamicColors(true)
	writeTableOutput(misc.NewThreadSafeWriter(view), data, false)

	lines := strings.Split(view.GetText(true), "\n")
	column := strings.Index(lines[2], " x ")
	for i, value := range []string{"y", "z", "w"} {
		if strings.Index(lines[3+i], " "+value+" ") != column {
			t.Errorf("columns don't line up:\n%s", strings.Join(lines, "\n"))
			break
		}
	}

	// The cut cell is shown without its color, which would stay on for the
	// rows after it
	for _, line := range strings.Split(view.GetText(false), "\n") {
		if strings.Contains(line, "ggg") && line != lines[4] {
			t.Errorf("the cut colored cell keeps its color: %q", line)
		}
	}
}

// Table columns line up with wide characters and headers longer than a
// column's width, measured in screen columns
func TestWriteTableOutputWidths(t *testing.T) {
	data := dao.TableOutput{
		Headers: []string{"server", strings.Repeat("h", 70), "next"},
		Rows: []dao.Row{
			{Columns: []string{"a", "日本語", "x"}},
			{Columns: []string{"b", "abc 😀", "y"}},
		},
	}
	view := tview.NewTextView().SetDynamicColors(true)
	writeTableOutput(misc.NewThreadSafeWriter(view), data, false)

	lines := strings.Split(view.GetText(true), "\n")
	// The screen column where value starts in line
	column := func(line, value string) int {
		return uniseg.StringWidth(line[:strings.Index(line, " "+value)+1])
	}
	want := column(lines[0], "next")
	for i, value := range []string{"x", "y"} {
		if got := column(lines[2+i], value); got != want {
			t.Errorf("columns don't line up, %s is at column %d, want %d:\n%s", value, got, want, strings.Join(lines, "\n"))
		}
	}
}

// A task that asks before running (confirm) or before each command (step)
// is refused, as the TUI can't ask
func TestRunInViewRefusesAsking(t *testing.T) {
	config := readRunnerTestConfig(t)
	for _, name := range []string{"stepped", "confirmed"} {
		shown := runInTestView(t, config, name, withOutput("text"))
		if !strings.Contains(shown, "Error: task "+name+" asks before running") || strings.Contains(shown, "task ran") {
			t.Errorf("doesn't refuse task %s:\n%s", name, shown)
		}
	}
}

// Canceling a run ends it, and the tasks after it don't run
func TestRunTasksInViewCancel(t *testing.T) {
	config := readRunnerTestConfig(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	t.Setenv("PID_FILE", pidFile)

	var tasks []dao.Task
	for _, name := range []string{"long", "brackets"} {
		task, err := config.GetTask(name)
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, *task)
	}
	server, err := config.GetServer("local")
	if err != nil {
		t.Fatal(err)
	}

	canceler := run.NewCanceler()
	view := tview.NewTextView().SetDynamicColors(true)
	done := make(chan bool)
	go func() {
		runTasksInView(&config, canceler, tasks, []dao.Server{*server}, misc.NewThreadSafeWriter(view), views.TSpec{})
		close(done)
	}()

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if data, _ := os.ReadFile(pidFile); len(data) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the long task didn't start")
		}
	}
	canceler.Cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run doesn't end when canceled")
	}
	if shown := view.GetText(true); !strings.Contains(shown, "Canceled") || strings.Contains(shown, "[ok] done") {
		t.Errorf("the run isn't canceled, or the task after it runs:\n%s", shown)
	}
}

// splitLines gives the lines of a cell, and is quick for a long one
func TestSplitLines(t *testing.T) {
	for s, want := range map[string][]string{
		"":         {""},
		"\n":       {""},
		"a":        {"a"},
		"a\n":      {"a"},
		"a\nb":     {"a", "b"},
		"a\n\nb\n": {"a", "", "b"},
		"a\n\n":    {"a", ""},
	} {
		if got := splitLines(s); !slices.Equal(got, want) {
			t.Errorf("splitLines(%q) is %q, want %q", s, got, want)
		}
	}

	// 1 MB on one line, such as minified JSON
	done := make(chan bool)
	go func() {
		splitLines(strings.Repeat("x", 1<<20))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("splitLines takes more than 5 s for a 1 MB line")
	}
}

// A run canceled while it connects ends, without listing the host it didn't
// reach as unreachable
func TestRunInViewCanceledWhileConnecting(t *testing.T) {
	config := readRunnerTestConfig(t)
	task, err := config.GetTask("brackets")
	if err != nil {
		t.Fatal(err)
	}

	// A server that accepts connections and never answers
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	password := "unused"
	silent := dao.Server{Name: "silent", Host: "127.0.0.1", Port: uint16(listener.Addr().(*net.TCPAddr).Port), User: "test", Password: &password}

	canceler := run.NewCanceler()
	time.AfterFunc(200*time.Millisecond, canceler.Cancel)
	view := tview.NewTextView().SetDynamicColors(true)
	done := make(chan error, 1)
	go func() {
		done <- runInView(&config, canceler, task, []dao.Server{silent}, misc.NewThreadSafeWriter(view), views.TSpec{})
	}()

	select {
	case err := <-done:
		if !errors.Is(err, run.ErrCanceled) {
			t.Errorf("run gives %v, want ErrCanceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run goes on connecting after Cancel")
	}
	if shown := view.GetText(true); strings.Contains(shown, "Unreachable") {
		t.Errorf("a canceled run lists unreachable hosts:\n%s", shown)
	}
}

// A task with output none shows only the commands that fail, not its output
func TestRunInViewOutputNone(t *testing.T) {
	config := readRunnerTestConfig(t)
	shown := runInTestView(t, config, "hidden", views.TSpec{})
	if strings.Contains(shown, "secret token") || !strings.Contains(shown, "only the commands that fail are shown") {
		t.Errorf("task with output none shows its output:\n%s", shown)
	}

	none := views.TSpec{Output: "none", Changed: views.TSpecOptions{Output: true}}
	shown = runInTestView(t, config, "fail", none)
	if strings.Contains(shown, "before") || !strings.Contains(shown, "fail: exit status 3") {
		t.Errorf("task with output none doesn't show its failed command:\n%s", shown)
	}
}

// Canceling a run stops its $(...) evaluations
func TestRunInViewCancelEvaluation(t *testing.T) {
	config := readRunnerTestConfig(t)
	task, err := config.GetTask("slow-env")
	if err != nil {
		t.Fatal(err)
	}
	server, err := config.GetServer("local")
	if err != nil {
		t.Fatal(err)
	}

	canceler := run.NewCanceler()
	time.AfterFunc(300*time.Millisecond, canceler.Cancel)
	view := tview.NewTextView().SetDynamicColors(true)
	done := make(chan error, 1)
	go func() {
		done <- runInView(&config, canceler, task, []dao.Server{*server}, misc.NewThreadSafeWriter(view), views.TSpec{})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run goes on evaluating $(...) after Cancel")
	}
	if shown := view.GetText(true); strings.Contains(shown, "slow-env ran") {
		t.Errorf("the canceled task runs:\n%s", shown)
	}
}

// A task with attach runs, and says that the TUI doesn't attach
func TestRunInViewAttach(t *testing.T) {
	config := readRunnerTestConfig(t)
	shown := runInTestView(t, config, "attached", withOutput("text"))
	if !strings.Contains(shown, "has attach, which the TUI doesn't do") || !strings.Contains(shown, "attached task ran") {
		t.Errorf("task with attach doesn't run with a note:\n%s", shown)
	}
}

// With output none, Omit Empty Rows and Columns don't change which failures
// are shown
func TestRunInViewOutputNoneOmitEmpty(t *testing.T) {
	config := readRunnerTestConfig(t)
	none := views.TSpec{
		Output:           "none",
		OmitEmptyRows:    true,
		OmitEmptyColumns: true,
		AnyErrorsFatal:   false,
		Changed:          views.TSpecOptions{Output: true, OmitEmptyRows: true, OmitEmptyColumns: true, AnyErrorsFatal: true},
	}
	shown := runInTestView(t, config, "quiet-fail", none, "quiet", "loud")
	if !strings.Contains(shown, "loud | loud-fail: exit status 1") || strings.Count(shown, "exit status") != 1 {
		t.Errorf("output none with omit empty doesn't show loud's failure once:\n%s", shown)
	}
}

// A refused task's $(...) env doesn't run
func TestRunInViewRefusesBeforeEnv(t *testing.T) {
	config := readRunnerTestConfig(t)
	mark := filepath.Join(t.TempDir(), "mark")
	t.Setenv("MARK_FILE", mark)

	shown := runInTestView(t, config, "stepped", withOutput("text"))
	if !strings.Contains(shown, "asks before running") {
		t.Fatalf("doesn't refuse task stepped:\n%s", shown)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("a refused task's $(...) env runs")
	}
}

// A task with NO_COLOR is shown without colors, in text and table output
func TestRunInViewNoColor(t *testing.T) {
	config := readRunnerTestConfig(t)

	// The line of the command's output, with the view's tags
	outputLine := func(name, output string) string {
		task, err := config.GetTask(name)
		if err != nil {
			t.Fatal(err)
		}
		server, err := config.GetServer("local")
		if err != nil {
			t.Fatal(err)
		}
		view := tview.NewTextView().SetDynamicColors(true)
		_ = runInView(&config, nil, task, []dao.Server{*server}, misc.NewThreadSafeWriter(view), withOutput(output))
		for _, line := range strings.Split(view.GetText(false), "\n") {
			if strings.Contains(line, "colored output") {
				return line
			}
		}
		t.Fatalf("%s doesn't show its output:\n%s", name, view.GetText(true))
		return ""
	}

	for _, output := range []string{"text", "table"} {
		if line := outputLine("colored", output); !strings.Contains(line, "[") {
			t.Errorf("output %s: colored output has no colors: %q", output, line)
		}
		if line := outputLine("no-color", output); strings.Contains(line, "[") {
			t.Errorf("output %s: a task with NO_COLOR is shown with colors: %q", output, line)
		}
	}
}
