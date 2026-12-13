package pages

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/rivo/uniseg"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/run"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
	"github.com/alajmo/sake/core/tui/views"
)

// runFromBeforeReload is shown in the output after a reload during a run
const runFromBeforeReload = "[yellow]A run from before the reload is still going on, its output isn't shown here. Ctrl-R works again when it's done.[-]\n"

// cancelRun cancels the run going on, if any, and says so in output
func cancelRun(running *atomic.Bool, canceler *run.Canceler, output *components.TOutput) {
	if running.Load() && !canceler.Canceled() {
		canceler.Cancel()
		output.Write("[yellow]Canceling the run[-]\n")
	}
}

// runTasksInView runs tasks one after another, like `sake run`, and stops at
// the first one that fails, or when canceler cancels the run
func runTasksInView(config *dao.Config, canceler *run.Canceler, tasks []dao.Task, servers []dao.Server, writer io.Writer, spec views.TSpec) {
	for i := range tasks {
		err := runInView(config, canceler, &tasks[i], servers, writer, spec)
		if canceler.Canceled() {
			_, _ = fmt.Fprintf(writer, "[yellow]Canceled[-]\n")
			return
		}
		if err == nil {
			continue
		}

		if rest := tasks[i+1:]; len(rest) > 0 {
			var names []string
			for _, task := range rest {
				names = append(names, task.ID)
			}
			_, _ = fmt.Fprintf(writer, "[yellow]Stopped, so these tasks didn't run: %s[-]\n", misc.Escape(strings.Join(names, ", ")))
		}
		return
	}
}

// runInView runs task on servers, like `sake run`, and writes its output to
// writer, the output view of the Run or Exec page. The options changed in the
// Options view override the task's spec, as flags do. Messages are written in
// the view's markup, command output is escaped so it's shown as is. It returns
// an error when `sake run` would, which stops a run of several tasks.
// canceler cancels the run's commands [optional].
//
// config is read on the event loop when the run starts, as a reload replaces
// misc.Config while the run goes on.
func runInView(config *dao.Config, canceler *run.Canceler, task *dao.Task, servers []dao.Server, writer io.Writer, spec views.TSpec) error {
	output := misc.NewEscapeWriter(writer)

	// Run a copy of the task: ParseTask writes the evaluated env into the
	// task's commands, which the config shares, so a later run would get the
	// values of $(...) from this one
	taskCopy := *task
	taskCopy.Tasks = slices.Clone(task.Tasks)
	task = &taskCopy

	// The same for the servers: ParseServers sorts them in the task's order
	// and adds bastions from the SSH config, which the next task would get
	servers = slices.Clone(servers)
	for i := range servers {
		servers[i].Bastions = slices.Clone(servers[i].Bastions)
	}

	runFlags, setRunFlags := spec.Flags()

	// Create Run struct. The TUI owns the terminal, so a host that needs an
	// answer (an unknown host key, or a passphrase) fails instead of asking.
	runner := &run.Run{
		LocalClients:  make(map[string]run.Client),
		RemoteClients: make(map[string]run.Client),
		Servers:       servers,
		Task:          task,
		Config:        *config,
		NoPrompt:      true,
		// Quitting the TUI stops the local commands, see RunTui
		OwnProcessGroups: true,
		Canceler:         canceler,
	}

	// Refuse a task before evaluating any of its $(...) env: the config sets
	// what's checked here, which the Options view doesn't change
	name := dao.SelectFirstNonEmpty(task.ID, task.Name)

	// A task that asks before running (or before each command) can't ask in
	// the TUI, and shouldn't run without asking
	if task.Spec.Confirm || task.Spec.Step {
		_, _ = fmt.Fprintf(writer, "[red]Error: task %s asks before running (confirm or step), which the TUI can't do, run it with `sake run` instead[-]\n", misc.Escape(name))
		return fmt.Errorf("task %s asks before running", name)
	}

	// attach opens an SSH session after the run, which the TUI doesn't do
	if task.Attach {
		_, _ = fmt.Fprintf(writer, "[yellow]Task %s has attach, which the TUI doesn't do, run it with `sake run` to attach[-]\n", misc.Escape(name))
	}

	// A tty command replaces the sake process, which would end the TUI
	for _, cmd := range task.Tasks {
		if cmd.TTY {
			_, _ = fmt.Fprintf(writer, "[red]Error: task %s uses tty, which can't run in the TUI, run it with `sake run` instead[-]\n", misc.Escape(name))
			return fmt.Errorf("task %s uses tty", name)
		}
	}

	if err := runner.SetKnownHostsFile(""); err != nil {
		_, _ = fmt.Fprintf(writer, "[red]Error setting the known hosts file: %s[-]\n", misc.Escape(err.Error()))
		return err
	}

	// Evaluate config env
	configEnv, err := dao.EvaluateEnvContext(canceler.Context(), config.Envs)
	if err != nil {
		_, _ = fmt.Fprintf(writer, "[red]Error evaluating config env: %s[-]\n", misc.Escape(err.Error()))
		return err
	}

	// Parse task
	err = runner.ParseTask(configEnv, []string{}, runFlags, setRunFlags)
	if err != nil {
		_, _ = fmt.Fprintf(writer, "[red]Error parsing task: %s[-]\n", misc.Escape(err.Error()))
		return err
	}

	// A task with NO_COLOR is shown without colors, as `sake run` does. Not
	// with run.CheckTaskNoColor, which turns them off for the whole TUI.
	noColor := slices.ContainsFunc(task.Envs, func(env string) bool {
		return strings.Split(env, "=")[0] == "NO_COLOR"
	})
	if noColor {
		output.WithoutColors()
	}

	// The output view isn't a terminal: don't pad headers to the terminal's
	// width. It shows text or a table.
	task.Theme.Text.HeaderFiller = ""
	task.Spec.Output = views.ViewOutput(task.Spec.Output)
	// Output none shows only the commands that fail: run as a table, which
	// has their errors (core holds start errors back for none), and show those
	hideOutput := task.Spec.Output == "none"
	if hideOutput {
		task.Spec.Output = "table"
	}

	// Parse servers
	errConnects, err := run.ParseServers(config.SSHConfigFile, &runner.Servers, runFlags, task.Spec.Order)
	if err != nil {
		_, _ = fmt.Fprintf(writer, "[red]Error parsing servers: %s[-]\n", misc.Escape(err.Error()))
		return err
	}

	if len(errConnects) > 0 {
		for _, e := range errConnects {
			_, _ = fmt.Fprintf(writer, "[red]Parse error for %s: %s[-]\n", misc.Escape(e.Name), misc.Escape(e.Reason))
		}
		return errors.New("servers can't be parsed")
	}

	// The passwords sudo asks for. The TUI owns the terminal, so a password
	// can't be asked for: a command that needs one fails with a message.
	if err := runner.ResolveBecomePasswords(runFlags); err != nil {
		_, _ = fmt.Fprintf(writer, "[red]Error getting the become password: %s[-]\n", misc.Escape(err.Error()))
		return err
	}

	// Set up clients
	numClients := len(servers) * 2
	clientCh := make(chan run.Client, numClients)
	errCh := make(chan run.ErrConnect, numClients)

	errConnect, err := runner.SetClients(task, runFlags, numClients, clientCh, errCh)
	if err != nil {
		_, _ = fmt.Fprintf(writer, "[red]Error setting up clients: %s[-]\n", misc.Escape(err.Error()))
		return err
	}
	// Close the connections to the reachable hosts, also when the run stops early
	defer runner.CleanupClients()

	// Canceled while connecting: the hosts it didn't reach aren't unreachable
	if canceler.Canceled() {
		return run.ErrCanceled
	}

	if len(errConnect) > 0 {
		_, _ = fmt.Fprintf(writer, "[yellow]Unreachable hosts:[-]\n")
		for _, e := range errConnect {
			_, _ = fmt.Fprintf(writer, "%s\n", misc.Escape(fmt.Sprintf("  - %s (%s): %s", e.Name, e.Host, e.Reason)))
		}
		if !task.Spec.IgnoreUnreachable {
			return errors.New("unreachable hosts")
		}
	}

	// Get reachable servers
	var reachableServers []dao.Server
	for _, server := range runner.Servers {
		if server.Local {
			reachableServers = append(reachableServers, server)
			continue
		}

		_, reachable := runner.RemoteClients[server.Name]
		if reachable {
			reachableServers = append(reachableServers, server)
		}
	}
	runner.Servers = reachableServers

	if len(runner.Servers) == 0 {
		_, _ = fmt.Fprintf(writer, "[yellow]No reachable servers[-]\n")
		return nil
	}

	// Execute task based on output type
	var runErr error
	if task.Spec.Output == "table" {
		// Table output
		var data dao.TableOutput
		var report dao.ReportData
		data, report, runErr = runner.Table(false, output)

		// Format table output for TUI. The failures are read from the whole
		// table, whose rows and columns match the report's.
		if hideOutput {
			writeFailures(writer, data, report, task.Spec.Print)
		} else {
			data = omitEmpty(data, task.Spec.OmitEmptyRows, task.Spec.OmitEmptyColumns)
			if len(data.Headers) > 0 && len(data.Rows) > 0 {
				writeTableOutput(writer, data, noColor)
			}
		}
	} else {
		// Text output (default)
		_, runErr = runner.Text(false, output, output)
	}
	writeRunError(writer, runErr)
	return runErr
}

// writeFailures shows the commands that failed, for a task with output none:
// the server, the command and the error, without the output
func writeFailures(writer io.Writer, data dao.TableOutput, report dao.ReportData, print string) {
	_, _ = fmt.Fprintf(writer, "[yellow]The task's output is none, so only the commands that fail are shown[-]\n")
	for i, row := range data.Rows {
		for j, status := range report.Tasks[i].Rows {
			if status.Status != dao.Failed && status.Status != dao.Ignored {
				continue
			}

			// The table puts the error after the output, except with print
			// stdout, which leaves out an exit error
			reason := fmt.Sprintf("exit code %d", status.ReturnCode)
			if print != "stdout" || status.ReturnCode == 0 {
				lines := splitLines(row.Columns[j+1])
				reason = lines[len(lines)-1]
			}
			if status.Status == dao.Ignored {
				reason += " (ignored)"
			}

			server := strings.TrimSpace(core.Strip(row.Columns[0]))
			_, _ = fmt.Fprintf(writer, "[red]%s[-]\n", misc.Escape(fmt.Sprintf("%s | %s: %s", server, data.Headers[j+1], reason)))
		}
	}
}

// writeRunError shows why a run stopped, as the CLI does on exit. An ExecError
// is a failed command, which the output already shows, so it's skipped.
func writeRunError(writer io.Writer, err error) {
	var execErr *core.ExecError
	if err == nil || errors.As(err, &execErr) {
		return
	}
	_, _ = fmt.Fprintf(writer, "[red]Error: %s[-]\n", misc.Escape(err.Error()))
}

// omitEmpty leaves out the rows with no output, and the columns that are
// empty in every row, as `sake run` does with omit_empty_rows and
// omit_empty_columns. The first column, the server, doesn't count as output.
func omitEmpty(data dao.TableOutput, rows bool, columns bool) dao.TableOutput {
	notEmpty := func(c string) bool { return c != "" }

	if rows {
		var kept []dao.Row
		for _, row := range data.Rows {
			if len(row.Columns) > 1 && slices.ContainsFunc(row.Columns[1:], notEmpty) {
				kept = append(kept, row)
			}
		}
		data.Rows = kept
	}

	if columns {
		var keep []int
		for i := range data.Headers {
			for _, row := range data.Rows {
				if i < len(row.Columns) && row.Columns[i] != "" {
					keep = append(keep, i)
					break
				}
			}
		}

		headers := make([]string, len(keep))
		for j, i := range keep {
			headers[j] = data.Headers[i]
		}
		kept := make([]dao.Row, len(data.Rows))
		for r, row := range data.Rows {
			kept[r].Columns = make([]string, len(keep))
			for j, i := range keep {
				if i < len(row.Columns) {
					kept[r].Columns[j] = row.Columns[i]
				}
			}
		}
		data.Headers = headers
		data.Rows = kept
	}

	return data
}

// writeTableOutput formats table data for TUI display
func writeTableOutput(writer io.Writer, data dao.TableOutput, noColor bool) {
	// Calculate column widths, in screen columns of the text shown, as
	// cellLine pads
	colWidths := make([]int, len(data.Headers))
	for i, header := range data.Headers {
		colWidths[i] = uniseg.StringWidth(header)
	}
	for _, row := range data.Rows {
		for i, col := range row.Columns {
			if i < len(colWidths) {
				// Handle multi-line output - use first line for width calc
				lines := splitLines(col)
				for _, line := range lines {
					if w := uniseg.StringWidth(core.Strip(line)); w > colWidths[i] {
						colWidths[i] = w
					}
				}
			}
		}
	}

	// Cap column widths at reasonable max
	maxColWidth := 60
	for i := range colWidths {
		if colWidths[i] > maxColWidth {
			colWidths[i] = maxColWidth
		}
	}

	// Print header, in the view's markup
	var header strings.Builder
	for i, name := range data.Headers {
		header.WriteString(cellLine(name, colWidths[i]) + "  ")
	}
	_, _ = fmt.Fprintf(writer, "[#d787ff::b]%s[-:-:-]\n", misc.Escape(header.String()))

	// The separator and the rows are command output, escape them after padding,
	// so widths are measured on the text that's shown
	rows := misc.NewEscapeWriter(writer)
	if noColor {
		rows.WithoutColors()
	}

	// Print separator
	for i := range data.Headers {
		_, _ = fmt.Fprintf(rows, "%s  ", repeatChar('-', colWidths[i]))
	}
	_, _ = fmt.Fprintf(rows, "\n")

	// Print rows
	for _, row := range data.Rows {
		// Get max lines in this row
		maxLines := 1
		rowLines := make([][]string, len(row.Columns))
		for i, col := range row.Columns {
			rowLines[i] = splitLines(col)
			if len(rowLines[i]) > maxLines {
				maxLines = len(rowLines[i])
			}
		}

		// Print each line of the row
		for lineIdx := 0; lineIdx < maxLines; lineIdx++ {
			for i := range row.Columns {
				var cellContent string
				if lineIdx < len(rowLines[i]) {
					cellContent = rowLines[i][lineIdx]
				}
				_, _ = fmt.Fprintf(rows, "%s  ", cellLine(cellContent, colWidths[i]))
			}
			_, _ = fmt.Fprintf(rows, "\n")
		}
	}
}

// cellLine returns line padded to width screen columns, measured on the text
// it shows, so ANSI escape sequences don't count and wide characters count
// twice. A colored line gets a reset, so that its colors end in its cell, and
// a line that's too long is cut, without colors.
func cellLine(line string, width int) string {
	shown := core.Strip(line)
	n := uniseg.StringWidth(shown)
	switch {
	case n > width:
		line, n = cutToWidth(shown, width)
	case shown != line:
		line += "\x1b[0m"
	}
	return line + strings.Repeat(" ", width-n)
}

// cutToWidth cuts s to at most width screen columns, ending it with "..." if
// there's room, and returns it with its width
func cutToWidth(s string, width int) (string, int) {
	suffix := ""
	if width > 3 {
		suffix = "..."
		width -= len(suffix)
	}

	var b strings.Builder
	n := 0
	graphemes := uniseg.NewGraphemes(s)
	for graphemes.Next() {
		w := graphemes.Width()
		if n+w > width {
			break
		}
		b.WriteString(graphemes.Str())
		n += w
	}
	return b.String() + suffix, n + len(suffix)
}

// splitLines returns the lines of s, without the newline that ends the last
// one, and one empty line for an empty s
func splitLines(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func repeatChar(c rune, n int) string {
	result := ""
	for i := 0; i < n; i++ {
		result += string(c)
	}
	return result
}
