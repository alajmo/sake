package run

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/jedib0t/go-pretty/v6/text"
	"golang.org/x/crypto/ssh"
	"golang.org/x/exp/slices"
	"golang.org/x/term"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/print"
)

func (run *Run) Text(dryRun bool) (dao.ReportData, error) {
	task := run.Task
	servers := run.Servers
	uServers := run.UnreachableServers

	prefixMaxLen, perr := calcMaxPrefixLength(run.RemoteClients, *task)
	if perr != nil {
		return dao.ReportData{}, perr
	}

	// TODO: reportData should be pointer?
	var reportData dao.ReportData
	reportData.Headers = append(reportData.Headers, "server")
	// Append Command names if set
	for _, subTask := range task.Tasks {
		reportData.Headers = append(reportData.Headers, subTask.Name)
	}
	// Populate the rows (server name is first cell, then commands and cmd output is set to empty string)
	for i, p := range servers {
		reportData.Tasks = append(reportData.Tasks, dao.ReportRow{Name: p.Host, Rows: []dao.Report{}})
		for range task.Tasks {
			reportData.Tasks[i].Rows = append(reportData.Tasks[i].Rows, dao.Report{})
		}
	}

	k := len(servers)
	for i, p := range uServers {
		reportData.Tasks = append(reportData.Tasks, dao.ReportRow{Name: p.Host, Rows: []dao.Report{}})
		for range task.Tasks {
			reportData.Tasks[k+i].Rows = append(reportData.Tasks[k+i].Rows, dao.Report{Status: dao.Unreachable})
		}
	}

	var err error
	switch task.Spec.Strategy {
	case "free":
		err = run.freeText(prefixMaxLen, reportData, dryRun)
	case "host_pinned":
		err = run.hostPinnedText(prefixMaxLen, reportData, dryRun)
	default: // linear
		err = run.linearText(prefixMaxLen, reportData, dryRun)
	}

	reportData.Status = make(map[dao.TaskStatus]int, 5)
	for i := range reportData.Tasks {
		reportData.Tasks[i].Status = make(map[dao.TaskStatus]int, 5)
		for j := range reportData.Tasks[i].Rows {
			if reportData.Tasks[i].Rows[j].Status == dao.Unreachable {
				status := reportData.Tasks[i].Rows[j].Status
				reportData.Tasks[i].Status[status] = 1
				reportData.Status[status] += 1
				break
			} else {
				status := reportData.Tasks[i].Rows[j].Status
				reportData.Tasks[i].Status[status] += 1
				reportData.Status[status] += 1
			}
		}
	}

	if err != nil && run.Task.Spec.AnyErrorsFatal {
		switch err := err.(type) {
		case *ssh.ExitError:
			return reportData, &core.ExecError{Err: err, ExitCode: err.ExitStatus()}
		case *exec.ExitError:
			return reportData, &core.ExecError{Err: err, ExitCode: err.ExitCode()}
		case *StartError:
			// The error is already shown in the output
			return reportData, &core.ExecError{Err: err, ExitCode: 1}
		default:
			return reportData, err
		}
	}

	return reportData, nil
}

func (run *Run) freeText(
	prefixMaxLen int,
	reportData dao.ReportData,
	dryRun bool,
) error {
	serverLen := len(run.Servers)
	taskLen := len(run.Task.Tasks)
	batch := int(run.Task.Spec.Batch)
	maxFailPercentage := run.Task.Spec.MaxFailPercentage
	var forks int
	if run.Task.Spec.Step {
		forks = 1
	} else {
		forks = CalcForks(batch, run.Task.Spec.Forks)
	}

	register := make(map[string]map[string]string)
	var runs []ServerTask
	for i := range run.Servers {
		register[run.Servers[i].Name] = map[string]string{}
		for j := range run.Task.Tasks {
			runs = append(runs, ServerTask{
				Server: &run.Servers[i],
				Task:   run.Task,
				Cmd:    &run.Task.Tasks[j],
				i:      i,
				j:      j,
			})
		}
	}

	// calculate how many total tasks
	quotient, remainder := serverLen/batch, serverLen%batch

	if remainder > 0 {
		quotient += 1
	}

	taskContinue := false
	failedHosts := make(chan bool, serverLen*taskLen)
	var mu sync.Mutex
	waitChan := make(chan struct{}, forks)
	for k := 0; k < quotient; k++ {
		var wg sync.WaitGroup
		errCh := make(chan error, batch*taskLen)

		start := k * batch * taskLen
		end := start + batch*taskLen

		if end > serverLen*taskLen {
			end = start + remainder*taskLen
		}

		// For each server task
		for i := range runs[start:end] {
			wg.Add(1)

			go func(
				r ServerTask,
				register map[string]string,
				errCh chan<- error,
				failedHosts chan<- bool,
				wg *sync.WaitGroup,
			) {
				defer wg.Done()
				waitChan <- struct{}{}

				if run.Task.Spec.Step && !taskContinue {
					taskOption, err := StepTaskExecute(r.Cmd.Name, r.Server.Host, &mu)
					if err != nil {
						errCh <- err
						failedHosts <- true
					}
					switch taskOption {
					case Yes:
					case No:
						<-waitChan
						return
					case Continue:
						taskContinue = true
					}
				}

				err := run.textWork(r, r.j, register, prefixMaxLen, reportData, dryRun, batch)
				<-waitChan
				if err != nil {
					errCh <- err
					failedHosts <- true
				}
			}(runs[start+i], register[runs[start+i].Server.Name], errCh, failedHosts, &wg)
		}

		wg.Wait()

		percentageFailed := uint8(math.Floor(float64(len(failedHosts)) / float64(serverLen) * 100))
		if percentageFailed > maxFailPercentage {
			close(errCh)
			return <-errCh
		}

		close(errCh)
	}

	return nil
}

func (run *Run) linearText(
	prefixMaxLen int,
	reportData dao.ReportData,
	dryRun bool,
) error {
	serverLen := len(run.Servers)
	taskLen := len(run.Task.Tasks)
	batch := int(run.Task.Spec.Batch)
	var forks int
	if run.Task.Spec.Step {
		forks = 1
	} else {
		forks = CalcForks(batch, run.Task.Spec.Forks)
	}
	maxFailPercentage := run.Task.Spec.MaxFailPercentage

	register := make(map[string]map[string]string)
	for i := range run.Servers {
		register[run.Servers[i].Name] = map[string]string{}
	}
	var runs []ServerTask
	for i := range run.Task.Tasks {
		for j := range run.Servers {
			runs = append(runs, ServerTask{
				Server: &run.Servers[j],
				Task:   run.Task,
				Cmd:    &run.Task.Tasks[i],
				i:      j,
				j:      i,
			})
		}
	}

	// calculate how many total tasks
	quotient, remainder := serverLen/batch, serverLen%batch

	if remainder > 0 {
		quotient += 1
	}
	numFailed := 0
	taskContinue := false
	failedHosts := make(map[string]bool, serverLen)
	waitChan := make(chan struct{}, forks)
	var mu sync.Mutex
	for t := 0; t < taskLen; t++ {
		var wg sync.WaitGroup

		errCh := make(chan error, serverLen)

		if run.Task.Theme.Text.Header != "" {
			if t > 0 {
				fmt.Println()
			}
			err := printTaskHeader(t, taskLen, run.Task.Tasks[t].Name, run.Task.Tasks[t].Desc, run.Task.Theme.Text)
			if err != nil {
				return err
			}
			fmt.Println()
		}

		// Per batch
		for k := 0; k < quotient; k++ {
			failedHostsCh := make(chan struct {
				string
				bool
			}, batch)

			start := t*serverLen + k*batch
			end := start + batch

			if end > (t+1)*serverLen {
				end = start + remainder
			}

			// Per task
			for _, r := range runs[start:end] {
				if failedHosts[r.Server.Name] {
					continue
				}

				waitChan <- struct{}{}

				if run.Task.Spec.Step && !taskContinue {
					taskOption, err := StepTaskExecute(run.Task.Tasks[t].Name, r.Server.Host, &mu)
					if err != nil {
						return err
					}

					switch taskOption {
					case Yes:
					case No:
						<-waitChan
						continue
					case Continue:
						taskContinue = true
					}
				}

				wg.Add(1)

				go func(
					r ServerTask,
					register map[string]string,
					errCh chan<- error,
					wg *sync.WaitGroup,
				) {
					defer wg.Done()

					err := run.textWork(r, 0, register, prefixMaxLen, reportData, dryRun, batch)
					<-waitChan
					if err != nil {
						errCh <- err
						failedHostsCh <- struct {
							string
							bool
						}{r.Server.Name, true}
					} else {
						failedHostsCh <- struct {
							string
							bool
						}{r.Server.Name, false}
					}
				}(r, register[r.Server.Name], errCh, &wg)
			}

			wg.Wait()

			close(failedHostsCh)
			for p := range failedHostsCh {
				failedHosts[p.string] = p.bool
				if p.bool {
					numFailed += 1
				}
			}

			percentageFailed := uint8(math.Floor(float64(numFailed) / float64(serverLen) * 100))
			if percentageFailed > maxFailPercentage {
				close(errCh)
				return <-errCh
			}
		}

		close(errCh)
	}

	return nil
}

func (run *Run) hostPinnedText(
	prefixMaxLen int,
	reportData dao.ReportData,
	dryRun bool,
) error {
	serverLen := len(run.Servers)
	taskLen := len(run.Task.Tasks)
	batch := int(run.Task.Spec.Batch)
	var forks int
	if run.Task.Spec.Step {
		forks = 1
	} else {
		forks = CalcForks(batch, run.Task.Spec.Forks)
	}
	maxFailPercentage := run.Task.Spec.MaxFailPercentage

	register := make(map[string]map[string]string)
	var runs []ServerTask
	for i := range run.Servers {
		register[run.Servers[i].Name] = map[string]string{}
		for j := range run.Task.Tasks {
			runs = append(runs, ServerTask{
				Server: &run.Servers[i],
				Task:   run.Task,
				Cmd:    &run.Task.Tasks[j],
				i:      i,
				j:      j,
			})
		}
	}

	// calculate how many total tasks
	quotient, remainder := serverLen/batch, serverLen%batch

	if remainder > 0 {
		quotient += 1
	}

	failedHosts := make(chan bool, serverLen)
	taskContinue := false
	waitChan := make(chan struct{}, forks)
	var mu sync.Mutex
	// Per batch
	for k := 0; k < quotient; k++ {
		var wg sync.WaitGroup
		errCh := make(chan error, batch)

		start := k * batch * taskLen
		end := start + batch*taskLen

		if end > serverLen*taskLen {
			end = start + remainder*taskLen
		}

		// Per server
		for t := start; t < end; t = t + taskLen {
			wg.Add(1)
			go func(
				r []ServerTask,
				register map[string]map[string]string,
				errCh chan<- error,
				failedHosts chan<- bool,
				wg *sync.WaitGroup,
			) {
				defer wg.Done()
				for i, j := range r {
					waitChan <- struct{}{}

					if run.Task.Spec.Step && !taskContinue {
						taskOption, err := StepTaskExecute(j.Cmd.Name, j.Server.Host, &mu)
						if err != nil {
							<-waitChan
							errCh <- err
							failedHosts <- true
							break
						}
						switch taskOption {
						case Yes:
						case No:
							<-waitChan
							continue
						case Continue:
							taskContinue = true
						}
					}

					if run.Task.Theme.Text.Header != "" && batch == 1 {
						fmt.Println()
						err := printTaskHeader(i, taskLen, j.Cmd.Name, j.Cmd.Desc, run.Task.Theme.Text)
						fmt.Println()
						if err != nil {
							<-waitChan
							errCh <- err
							failedHosts <- true
							break
						}
					}

					err := run.textWork(j, 0, register[j.Server.Name], prefixMaxLen, reportData, dryRun, batch)
					<-waitChan
					if err != nil {
						errCh <- err
						failedHosts <- true
						break
					}
				}
			}(runs[t:t+taskLen], register, errCh, failedHosts, &wg)
		}

		wg.Wait()

		percentageFailed := uint8(math.Floor(float64(len(failedHosts)) / float64(serverLen) * 100))
		if percentageFailed > maxFailPercentage {
			close(errCh)
			return <-errCh
		}

		close(errCh)
	}

	return nil
}

func (run *Run) textWork(
	r ServerTask,
	si int,
	register map[string]string,
	prefixMaxLen int,
	reportData dao.ReportData,
	dryRun bool,
	batch int,
) error {
	numTasks := len(r.Task.Tasks)

	var registerEnvs []string
	run.registerMu.Lock()
	for k, v := range register {
		envStdout := fmt.Sprintf("%v=%v", k, v)
		registerEnvs = append(registerEnvs, envStdout)
	}
	run.registerMu.Unlock()
	combinedEnvs := dao.MergeEnvs(r.Cmd.Envs, r.Server.Envs, registerEnvs)
	var client Client
	if r.Cmd.Local || r.Server.Local {
		client = run.LocalClients[r.Server.Name]
	} else {
		client = run.RemoteClients[r.Server.Name]
	}

	prefix, err := getPrefixer(client, r.i, prefixMaxLen, r.Task.Theme.Text, batch)
	if err != nil {
		return err
	}

	shell := dao.SelectFirstNonEmpty((*r.Cmd).Shell, r.Task.Shell, r.Server.Shell, run.Config.Shell)
	shell = core.FormatShell(shell)
	workDir := getWorkDir(r.Cmd.Local || r.Server.Local || r.Cmd.TTY, *r.Cmd, *r.Server)
	t := TaskContext{
		rIndex:   r.i,
		cIndex:   r.j,
		client:   client,
		dryRun:   dryRun,
		env:      combinedEnvs,
		workDir:  workDir,
		shell:    shell,
		cmd:      r.Cmd.Cmd,
		desc:     r.Cmd.Desc,
		name:     r.Cmd.Name,
		numTasks: numTasks,
		tty:      r.Cmd.TTY,
		print:    r.Task.Spec.Print,
	}

	start := time.Now()
	var wg sync.WaitGroup
	out, stdout, stderr, err := runTextCmd(si, t, prefix, r.Cmd.Register, &wg)
	reportData.Tasks[r.i].Rows[r.j].Duration = time.Since(start)

	// Add exit code to reportData
	var errCode int
	switch err := err.(type) {
	case *ssh.ExitError:
		errCode = err.ExitStatus()
	case *exec.ExitError:
		errCode = err.ExitCode()
	case *StartError:
		errCode = 1
	case *template.ExecError:
		return err
	case *core.TemplateParseError:
		return err
	}

	reportData.Tasks[r.i].Rows[r.j].ReturnCode = errCode

	// TODO: Add skipped env variable
	if r.Cmd.Register != "" {
		run.registerMu.Lock()
		register[r.Cmd.Register] = strings.TrimSuffix(out, "\n")
		register[r.Cmd.Register+"_stdout"] = stdout
		register[r.Cmd.Register+"_stderr"] = stderr
		register[r.Cmd.Register+"_rc"] = fmt.Sprint(reportData.Tasks[t.rIndex].Rows[r.j].ReturnCode)
		if err != nil {
			register[r.Cmd.Register+"_failed"] = "true"
			if r.Task.Spec.IgnoreErrors || r.Cmd.IgnoreErrors {
				register[r.Cmd.Register+"_status"] = "ignored"
			} else {
				register[r.Cmd.Register+"_status"] = "failed"
			}
		} else {
			register[r.Cmd.Register+"_failed"] = "false"
			register[r.Cmd.Register+"_status"] = "ok"
		}
		run.registerMu.Unlock()
	}

	if err != nil {
		if r.Task.Spec.IgnoreErrors || r.Cmd.IgnoreErrors {
			reportData.Tasks[r.i].Rows[r.j].Status = dao.Ignored
			return nil
		} else {
			reportData.Tasks[r.i].Rows[r.j].Status = dao.Failed
			return err
		}
	}

	reportData.Tasks[r.i].Rows[r.j].Status = dao.Ok

	return nil
}

func runTextCmd(
	i int,
	t TaskContext,
	prefix string,
	register string,
	wg *sync.WaitGroup,
) (string, string, string, error) {
	buf := new(bytes.Buffer)
	bufOut := new(bytes.Buffer)
	bufErr := new(bytes.Buffer)

	if t.dryRun {
		printCmd(prefix, t.cmd)
		return buf.String(), bufOut.String(), bufErr.String(), nil
	}

	printErr := func(err error) {
		// Always show why a command didn't start, as it has no other output
		var startErr *StartError
		if t.print != "stdout" || errors.As(err, &startErr) {
			if prefix != "" {
				fmt.Printf("%s%s\n", prefix, err.Error())
			} else {
				fmt.Printf("%s\n", err.Error())
			}
		}
	}

	if t.tty {
		// ExecTTY only returns if the command didn't start
		if err := ExecTTY(t.cmd, t.env, t.workDir); err != nil {
			err = &StartError{Err: err}
			printErr(err)
			return buf.String(), bufOut.String(), bufErr.String(), err
		}
		return buf.String(), bufOut.String(), bufErr.String(), nil
	}

	if err := t.client.Run(i, t.env, t.workDir, t.shell, t.cmd); err != nil {
		err = &StartError{Err: err}
		printErr(err)
		return buf.String(), bufOut.String(), bufErr.String(), err
	}

	// Copy over commands STDOUT.
	wg.Add(1)
	go func(client Client) {
		defer wg.Done()
		var err error

		if register == "" {
			if t.print != "stderr" {
				if prefix != "" {
					_, err = io.Copy(os.Stdout, core.NewPrefixer(client.Stdout(i), prefix))
				} else {
					_, err = io.Copy(os.Stdout, client.Stdout(i))
				}
			}
		} else {
			if t.print != "stderr" {
				mw := io.MultiWriter(buf, bufOut)
				r := io.TeeReader(client.Stdout(i), mw)
				// TODO: Refactor to NewReader: https://pkg.go.dev/golang.org/x/text/transform?utm_source=godoc#NewReader
				if prefix != "" {
					_, err = io.Copy(os.Stdout, core.NewPrefixer(r, prefix))
				} else {
					_, err = io.Copy(os.Stdout, r)
				}
			} else { // don't write to stdout
				mw := io.MultiWriter(buf, bufOut)
				r := io.TeeReader(client.Stdout(i), mw)
				// TODO: Refactor to NewReader: https://pkg.go.dev/golang.org/x/text/transform?utm_source=godoc#NewReader
				_, err = io.Copy(mw, r)
			}
		}

		if err != nil && err != io.EOF {
			fmt.Fprintf(os.Stderr, "%v", err)
		}
	}(t.client)

	// Copy over tasks's STDERR.
	wg.Add(1)
	go func(client Client) {
		defer wg.Done()
		var err error

		if register == "" {
			if t.print != "stdout" {
				if prefix != "" {
					_, err = io.Copy(os.Stderr, core.NewPrefixer(client.Stderr(i), prefix))
				} else {
					_, err = io.Copy(os.Stderr, client.Stderr(i))
				}
			}
		} else {
			if t.print != "stdout" {
				mw := io.MultiWriter(buf, bufErr)
				r := io.TeeReader(client.Stderr(i), mw)
				// TODO: Refactor to NewReader: https://pkg.go.dev/golang.org/x/text/transform?utm_source=godoc#NewReader
				if prefix != "" {
					_, err = io.Copy(os.Stderr, core.NewPrefixer(r, prefix))
				} else {
					_, err = io.Copy(os.Stderr, r)
				}
			} else { // don't write to stdout
				mw := io.MultiWriter(buf, bufErr)
				r := io.TeeReader(client.Stderr(i), mw)
				// TODO: Refactor to NewReader: https://pkg.go.dev/golang.org/x/text/transform?utm_source=godoc#NewReader
				_, err = io.Copy(mw, r)
			}
		}

		if err != nil && err != io.EOF {
			fmt.Fprintf(os.Stderr, "%v", err)
		}
	}(t.client)

	wg.Wait()

	if err := t.client.Wait(i); err != nil {
		printErr(err)
		return buf.String(), bufOut.String(), bufErr.String(), err
	}

	return buf.String(), bufOut.String(), bufErr.String(), nil
}

func headerTemplate(header string, data HeaderData) (string, error) {
	tmpl, err := template.New("header.tmpl").Parse(header)
	if err != nil {
		return "", &core.TemplateParseError{Msg: err.Error()}
	}

	buf := &bytes.Buffer{}
	err = tmpl.Execute(buf, data)
	if err != nil {
		return "", &core.TemplateParseError{Msg: err.Error()}
	}

	s := buf.String()

	return s, nil
}

type HeaderData struct {
	Name     string
	Desc     string
	Index    int
	NumTasks int
}

func (h HeaderData) Style(s any, args ...string) string {
	v := core.AnyToString(s)
	colors := text.Colors{}

	for _, k := range args {
		switch {
		case strings.Contains(k, "fg_"):
			fg := print.GetFg(strings.TrimPrefix(k, "fg_"))
			colors = append(colors, *fg)
		case strings.Contains(k, "bg_"):
			bg := print.GetBg(strings.TrimPrefix(k, "bg_"))
			colors = append(colors, *bg)
		case slices.Contains([]string{"normal", "bold", "faint", "italic", "underline", "crossed_out"}, k):
			attr := print.GetAttr(k)
			colors = append(colors, *attr)
		}
	}

	return colors.Sprint(v)
}

func PrintHeader(value string, ts dao.Text, padding bool) {
	width, _, _ := term.GetSize(0)
	headerLength := len(core.Strip(value))
	headerName := text.Colors{text.Reset, text.Bold}
	var header string
	if fillerLen := width - headerLength - 1; ts.HeaderFiller != "" && fillerLen > 0 {
		header = fmt.Sprintf("\n%s%s\n", headerName.Sprint(value), strings.Repeat(ts.HeaderFiller, fillerLen))
	} else {
		header = fmt.Sprintf("\n%s\n", headerName.Sprint(value))
	}

	if padding {
		fmt.Println(header)
	} else {
		fmt.Printf("%s", header)
	}
}

func printTaskHeader(i int, numTasks int, name string, desc string, ts dao.Text) error {
	data := HeaderData{
		Name:     name,
		Desc:     desc,
		Index:    i + 1,
		NumTasks: numTasks,
	}
	header, err := headerTemplate(ts.Header, data)
	if err != nil {
		return err
	}

	width, _, _ := term.GetSize(0)
	headerLength := len(core.Strip(header))
	if fillerLen := width - headerLength - 1; ts.HeaderFiller != "" && fillerLen > 0 {
		header = fmt.Sprintf("%s%s", header, strings.Repeat(ts.HeaderFiller, fillerLen))
	}

	fmt.Println(header)

	return nil
}

func PrefixTemplate(prefix string, data PrefixData) (string, error) {
	tmpl, err := template.New("prefix.tmpl").Parse(prefix)
	if err != nil {
		return "", &core.TemplateParseError{Msg: err.Error()}
	}

	buf := &bytes.Buffer{}
	err = tmpl.Execute(buf, data)
	if err != nil {
		return "", &core.TemplateParseError{Msg: err.Error()}
	}

	s := buf.String()

	return s, nil
}

type PrefixData struct {
	Name  string
	Host  string
	User  string
	Index int
	Port  uint16
}

func (h PrefixData) Style(s any, args ...string) string {
	v := core.AnyToString(s)
	colors := text.Colors{}

	for _, k := range args {
		switch {
		case strings.Contains(k, "fg_"):
			fg := print.GetFg(strings.TrimPrefix(k, "fg_"))
			colors = append(colors, *fg)
		case strings.Contains(k, "bg_"):
			bg := print.GetBg(strings.TrimPrefix(k, "bg_"))
			colors = append(colors, *bg)
		case slices.Contains([]string{"normal", "bold", "faint", "italic", "underline", "crossed_out"}, k):
			attr := print.GetAttr(k)
			colors = append(colors, *attr)
		}
	}

	return colors.Sprint(v)
}

func getPrefixer(client Client, i int, prefixMaxLen int, ts dao.Text, batch int) (string, error) {
	if ts.Prefix == "" {
		return "", nil
	}

	name, host, user, port := client.Prefix()
	data := PrefixData{
		Name:  name,
		Host:  host,
		User:  user,
		Port:  port,
		Index: i,
	}
	prefix, err := PrefixTemplate(ts.Prefix, data)
	if err != nil {
		return "", err
	}

	prefixLen := len(prefix)

	// When batch = 1 correctly align the prefix to current prefix
	// When batch > 1 correctly align the prefix to the largest prefix
	var prefixString string
	if batch > 1 && prefixLen < prefixMaxLen { // Left padding.
		prefixString = prefix + strings.Repeat(" ", prefixMaxLen-prefixLen) + " | "
	} else {
		prefixString = prefix + " | "
	}

	var prefixColor *text.Color
	if len(ts.PrefixColors) < 1 {
		prefixColor = print.GetFg("")
	} else {
		prefixColor = print.GetFg(ts.PrefixColors[i%len(ts.PrefixColors)])
	}

	if prefixColor != nil {
		prefix = prefixColor.Sprint(prefixString)
	} else {
		prefix = prefixString
	}

	return prefix, nil
}

func getPrefixLength(client Client, i int, ts dao.Text) (int, error) {
	if ts.Prefix == "" {
		return 0, nil
	}

	name, host, user, port := client.Prefix()
	data := PrefixData{
		Name:  name,
		Host:  host,
		User:  user,
		Port:  port,
		Index: i,
	}
	prefix, err := PrefixTemplate(ts.Prefix, data)
	if err != nil {
		return 0, err
	}

	prefixLen := len(prefix)

	return prefixLen, nil
}

func calcMaxPrefixLength(clients map[string]Client, task dao.Task) (int, error) {
	var prefixMaxLen = 0
	i := 0
	for _, c := range clients {
		prefixLen, err := getPrefixLength(c, i, task.Theme.Text)
		if err != nil {
			return 0, err
		}

		if prefixLen > prefixMaxLen {
			prefixMaxLen = prefixLen
		}
		i += 1
	}

	return prefixMaxLen, nil
}

func printCmd(prefix string, cmd string) {
	scanner := bufio.NewScanner(strings.NewReader(cmd))
	for scanner.Scan() {
		fmt.Printf("%s%s\n", prefix, scanner.Text())
	}
}

// TextTUI runs tasks and writes output to provided writers instead of os.Stdout/os.Stderr
func (run *Run) TextTUI(dryRun bool, stdout io.Writer, stderr io.Writer) (dao.ReportData, error) {
	task := run.Task
	servers := run.Servers
	uServers := run.UnreachableServers

	prefixMaxLen, perr := calcMaxPrefixLength(run.RemoteClients, *task)
	if perr != nil {
		return dao.ReportData{}, perr
	}

	var reportData dao.ReportData
	reportData.Headers = append(reportData.Headers, "server")
	for _, subTask := range task.Tasks {
		reportData.Headers = append(reportData.Headers, subTask.Name)
	}
	for i, p := range servers {
		reportData.Tasks = append(reportData.Tasks, dao.ReportRow{Name: p.Host, Rows: []dao.Report{}})
		for range task.Tasks {
			reportData.Tasks[i].Rows = append(reportData.Tasks[i].Rows, dao.Report{})
		}
	}

	k := len(servers)
	for i, p := range uServers {
		reportData.Tasks = append(reportData.Tasks, dao.ReportRow{Name: p.Host, Rows: []dao.Report{}})
		for range task.Tasks {
			reportData.Tasks[k+i].Rows = append(reportData.Tasks[k+i].Rows, dao.Report{Status: dao.Unreachable})
		}
	}

	var err error
	switch task.Spec.Strategy {
	case "free":
		err = run.freeTextTUI(prefixMaxLen, reportData, dryRun, stdout, stderr)
	case "host_pinned":
		err = run.hostPinnedTextTUI(prefixMaxLen, reportData, dryRun, stdout, stderr)
	default: // linear
		err = run.linearTextTUI(prefixMaxLen, reportData, dryRun, stdout, stderr)
	}

	reportData.Status = make(map[dao.TaskStatus]int, 5)
	for i := range reportData.Tasks {
		reportData.Tasks[i].Status = make(map[dao.TaskStatus]int, 5)
		for j := range reportData.Tasks[i].Rows {
			if reportData.Tasks[i].Rows[j].Status == dao.Unreachable {
				status := reportData.Tasks[i].Rows[j].Status
				reportData.Tasks[i].Status[status] = 1
				reportData.Status[status] += 1
				break
			} else {
				status := reportData.Tasks[i].Rows[j].Status
				reportData.Tasks[i].Status[status] += 1
				reportData.Status[status] += 1
			}
		}
	}

	if err != nil && run.Task.Spec.AnyErrorsFatal {
		switch err := err.(type) {
		case *ssh.ExitError:
			return reportData, &core.ExecError{Err: err, ExitCode: err.ExitStatus()}
		case *exec.ExitError:
			return reportData, &core.ExecError{Err: err, ExitCode: err.ExitCode()}
		case *StartError:
			// The error is already shown in the output
			return reportData, &core.ExecError{Err: err, ExitCode: 1}
		default:
			return reportData, err
		}
	}

	return reportData, nil
}

func (run *Run) linearTextTUI(
	prefixMaxLen int,
	reportData dao.ReportData,
	dryRun bool,
	stdout io.Writer,
	stderr io.Writer,
) error {
	serverLen := len(run.Servers)
	taskLen := len(run.Task.Tasks)
	batch := int(run.Task.Spec.Batch)
	forks := CalcForks(batch, run.Task.Spec.Forks)
	maxFailPercentage := run.Task.Spec.MaxFailPercentage

	register := make(map[string]map[string]string)
	for i := range run.Servers {
		register[run.Servers[i].Name] = map[string]string{}
	}
	var runs []ServerTask
	for i := range run.Task.Tasks {
		for j := range run.Servers {
			runs = append(runs, ServerTask{
				Server: &run.Servers[j],
				Task:   run.Task,
				Cmd:    &run.Task.Tasks[i],
				i:      j,
				j:      i,
			})
		}
	}

	quotient, remainder := serverLen/batch, serverLen%batch

	if remainder > 0 {
		quotient += 1
	}
	numFailed := 0
	failedHosts := make(map[string]bool, serverLen)
	waitChan := make(chan struct{}, forks)
	for t := 0; t < taskLen; t++ {
		var wg sync.WaitGroup

		errCh := make(chan error, serverLen)

		if run.Task.Theme.Text.Header != "" {
			if t > 0 {
				_, _ = fmt.Fprintln(stdout)
			}
			err := printTaskHeaderTUI(t, taskLen, run.Task.Tasks[t].Name, run.Task.Tasks[t].Desc, run.Task.Theme.Text, stdout)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintln(stdout)
		}

		for k := 0; k < quotient; k++ {
			failedHostsCh := make(chan struct {
				string
				bool
			}, batch)

			start := t*serverLen + k*batch
			end := start + batch

			if end > (t+1)*serverLen {
				end = start + remainder
			}

			for _, r := range runs[start:end] {
				if failedHosts[r.Server.Name] {
					continue
				}

				waitChan <- struct{}{}

				wg.Add(1)

				go func(
					r ServerTask,
					register map[string]string,
					errCh chan<- error,
					wg *sync.WaitGroup,
				) {
					defer wg.Done()

					err := run.textWorkTUI(r, 0, register, prefixMaxLen, reportData, dryRun, batch, stdout, stderr)
					<-waitChan
					if err != nil {
						errCh <- err
						failedHostsCh <- struct {
							string
							bool
						}{r.Server.Name, true}
					} else {
						failedHostsCh <- struct {
							string
							bool
						}{r.Server.Name, false}
					}
				}(r, register[r.Server.Name], errCh, &wg)
			}

			wg.Wait()

			close(failedHostsCh)
			for p := range failedHostsCh {
				failedHosts[p.string] = p.bool
				if p.bool {
					numFailed += 1
				}
			}

			percentageFailed := uint8(math.Floor(float64(numFailed) / float64(serverLen) * 100))
			if percentageFailed > maxFailPercentage {
				close(errCh)
				return <-errCh
			}
		}

		close(errCh)
	}

	return nil
}

func (run *Run) freeTextTUI(
	prefixMaxLen int,
	reportData dao.ReportData,
	dryRun bool,
	stdout io.Writer,
	stderr io.Writer,
) error {
	serverLen := len(run.Servers)
	taskLen := len(run.Task.Tasks)
	batch := int(run.Task.Spec.Batch)
	maxFailPercentage := run.Task.Spec.MaxFailPercentage
	forks := CalcForks(batch, run.Task.Spec.Forks)

	register := make(map[string]map[string]string)
	var runs []ServerTask
	for i := range run.Servers {
		register[run.Servers[i].Name] = map[string]string{}
		for j := range run.Task.Tasks {
			runs = append(runs, ServerTask{
				Server: &run.Servers[i],
				Task:   run.Task,
				Cmd:    &run.Task.Tasks[j],
				i:      i,
				j:      j,
			})
		}
	}

	quotient, remainder := serverLen/batch, serverLen%batch

	if remainder > 0 {
		quotient += 1
	}

	failedHosts := make(chan bool, serverLen*taskLen)
	var mu sync.Mutex
	waitChan := make(chan struct{}, forks)
	for k := 0; k < quotient; k++ {
		var wg sync.WaitGroup
		errCh := make(chan error, batch*taskLen)

		start := k * batch * taskLen
		end := start + batch*taskLen

		if end > serverLen*taskLen {
			end = start + remainder*taskLen
		}

		for i := range runs[start:end] {
			wg.Add(1)

			go func(
				r ServerTask,
				register map[string]string,
				errCh chan<- error,
				failedHosts chan<- bool,
				wg *sync.WaitGroup,
			) {
				defer wg.Done()
				waitChan <- struct{}{}

				mu.Lock()
				err := run.textWorkTUI(r, r.j, register, prefixMaxLen, reportData, dryRun, batch, stdout, stderr)
				mu.Unlock()

				<-waitChan
				if err != nil {
					errCh <- err
					failedHosts <- true
				}
			}(runs[start+i], register[runs[start+i].Server.Name], errCh, failedHosts, &wg)
		}

		wg.Wait()

		percentageFailed := uint8(math.Floor(float64(len(failedHosts)) / float64(serverLen) * 100))
		if percentageFailed > maxFailPercentage {
			close(errCh)
			return <-errCh
		}

		close(errCh)
	}

	return nil
}

func (run *Run) hostPinnedTextTUI(
	prefixMaxLen int,
	reportData dao.ReportData,
	dryRun bool,
	stdout io.Writer,
	stderr io.Writer,
) error {
	serverLen := len(run.Servers)
	taskLen := len(run.Task.Tasks)
	batch := int(run.Task.Spec.Batch)
	forks := CalcForks(batch, run.Task.Spec.Forks)
	maxFailPercentage := run.Task.Spec.MaxFailPercentage

	register := make(map[string]map[string]string)
	var runs []ServerTask
	for i := range run.Servers {
		register[run.Servers[i].Name] = map[string]string{}
		for j := range run.Task.Tasks {
			runs = append(runs, ServerTask{
				Server: &run.Servers[i],
				Task:   run.Task,
				Cmd:    &run.Task.Tasks[j],
				i:      i,
				j:      j,
			})
		}
	}

	quotient, remainder := serverLen/batch, serverLen%batch

	if remainder > 0 {
		quotient += 1
	}

	failedHosts := make(chan bool, serverLen)
	waitChan := make(chan struct{}, forks)
	var mu sync.Mutex
	for k := 0; k < quotient; k++ {
		var wg sync.WaitGroup
		errCh := make(chan error, batch)

		start := k * batch * taskLen
		end := start + batch*taskLen

		if end > serverLen*taskLen {
			end = start + remainder*taskLen
		}

		for t := start; t < end; t = t + taskLen {
			wg.Add(1)
			go func(
				r []ServerTask,
				register map[string]map[string]string,
				errCh chan<- error,
				failedHosts chan<- bool,
				wg *sync.WaitGroup,
			) {
				defer wg.Done()
				for i, j := range r {
					waitChan <- struct{}{}

					if run.Task.Theme.Text.Header != "" && batch == 1 {
						mu.Lock()
						_, _ = fmt.Fprintln(stdout)
						err := printTaskHeaderTUI(i, taskLen, j.Cmd.Name, j.Cmd.Desc, run.Task.Theme.Text, stdout)
						_, _ = fmt.Fprintln(stdout)
						mu.Unlock()
						if err != nil {
							<-waitChan
							errCh <- err
							failedHosts <- true
							break
						}
					}

					err := run.textWorkTUI(j, 0, register[j.Server.Name], prefixMaxLen, reportData, dryRun, batch, stdout, stderr)
					<-waitChan
					if err != nil {
						errCh <- err
						failedHosts <- true
						break
					}
				}
			}(runs[t:t+taskLen], register, errCh, failedHosts, &wg)
		}

		wg.Wait()

		percentageFailed := uint8(math.Floor(float64(len(failedHosts)) / float64(serverLen) * 100))
		if percentageFailed > maxFailPercentage {
			close(errCh)
			return <-errCh
		}

		close(errCh)
	}

	return nil
}

func (run *Run) textWorkTUI(
	r ServerTask,
	si int,
	register map[string]string,
	prefixMaxLen int,
	reportData dao.ReportData,
	dryRun bool,
	batch int,
	stdout io.Writer,
	stderr io.Writer,
) error {
	numTasks := len(r.Task.Tasks)

	var registerEnvs []string
	run.registerMu.Lock()
	for k, v := range register {
		envStdout := fmt.Sprintf("%v=%v", k, v)
		registerEnvs = append(registerEnvs, envStdout)
	}
	run.registerMu.Unlock()
	combinedEnvs := dao.MergeEnvs(r.Cmd.Envs, r.Server.Envs, registerEnvs)
	var client Client
	if r.Cmd.Local || r.Server.Local {
		client = run.LocalClients[r.Server.Name]
	} else {
		client = run.RemoteClients[r.Server.Name]
	}

	prefix, err := getPrefixer(client, r.i, prefixMaxLen, r.Task.Theme.Text, batch)
	if err != nil {
		return err
	}

	shell := dao.SelectFirstNonEmpty((*r.Cmd).Shell, r.Task.Shell, r.Server.Shell, run.Config.Shell)
	shell = core.FormatShell(shell)
	workDir := getWorkDir(r.Cmd.Local || r.Server.Local || r.Cmd.TTY, *r.Cmd, *r.Server)
	t := TaskContext{
		rIndex:   r.i,
		cIndex:   r.j,
		client:   client,
		dryRun:   dryRun,
		env:      combinedEnvs,
		workDir:  workDir,
		shell:    shell,
		cmd:      r.Cmd.Cmd,
		desc:     r.Cmd.Desc,
		name:     r.Cmd.Name,
		numTasks: numTasks,
		tty:      r.Cmd.TTY,
		print:    r.Task.Spec.Print,
	}

	start := time.Now()
	var wg sync.WaitGroup
	out, stdoutStr, stderrStr, err := runTextCmdTUI(si, t, prefix, r.Cmd.Register, &wg, stdout, stderr)
	reportData.Tasks[r.i].Rows[r.j].Duration = time.Since(start)

	var errCode int
	switch err := err.(type) {
	case *ssh.ExitError:
		errCode = err.ExitStatus()
	case *exec.ExitError:
		errCode = err.ExitCode()
	case *StartError:
		errCode = 1
	case *template.ExecError:
		return err
	case *core.TemplateParseError:
		return err
	}

	reportData.Tasks[r.i].Rows[r.j].ReturnCode = errCode

	if r.Cmd.Register != "" {
		run.registerMu.Lock()
		register[r.Cmd.Register] = strings.TrimSuffix(out, "\n")
		register[r.Cmd.Register+"_stdout"] = stdoutStr
		register[r.Cmd.Register+"_stderr"] = stderrStr
		register[r.Cmd.Register+"_rc"] = fmt.Sprint(reportData.Tasks[t.rIndex].Rows[r.j].ReturnCode)
		if err != nil {
			register[r.Cmd.Register+"_failed"] = "true"
			if r.Task.Spec.IgnoreErrors || r.Cmd.IgnoreErrors {
				register[r.Cmd.Register+"_status"] = "ignored"
			} else {
				register[r.Cmd.Register+"_status"] = "failed"
			}
		} else {
			register[r.Cmd.Register+"_failed"] = "false"
			register[r.Cmd.Register+"_status"] = "ok"
		}
		run.registerMu.Unlock()
	}

	if err != nil {
		if r.Task.Spec.IgnoreErrors || r.Cmd.IgnoreErrors {
			reportData.Tasks[r.i].Rows[r.j].Status = dao.Ignored
			return nil
		} else {
			reportData.Tasks[r.i].Rows[r.j].Status = dao.Failed
			return err
		}
	}

	reportData.Tasks[r.i].Rows[r.j].Status = dao.Ok

	return nil
}

func runTextCmdTUI(
	i int,
	t TaskContext,
	prefix string,
	register string,
	wg *sync.WaitGroup,
	stdout io.Writer,
	stderr io.Writer,
) (string, string, string, error) {
	buf := new(bytes.Buffer)
	bufOut := new(bytes.Buffer)
	bufErr := new(bytes.Buffer)

	if t.dryRun {
		printCmdTUI(prefix, t.cmd, stdout)
		return buf.String(), bufOut.String(), bufErr.String(), nil
	}

	printErr := func(err error) {
		// Always show why a command didn't start, as it has no other output
		var startErr *StartError
		if t.print != "stdout" || errors.As(err, &startErr) {
			if prefix != "" {
				_, _ = fmt.Fprintf(stdout, "%s%s\n", prefix, err.Error())
			} else {
				_, _ = fmt.Fprintf(stdout, "%s\n", err.Error())
			}
		}
	}

	if t.tty {
		// ExecTTY only returns if the command didn't start
		if err := ExecTTY(t.cmd, t.env, t.workDir); err != nil {
			err = &StartError{Err: err}
			printErr(err)
			return buf.String(), bufOut.String(), bufErr.String(), err
		}
		return buf.String(), bufOut.String(), bufErr.String(), nil
	}

	if err := t.client.Run(i, t.env, t.workDir, t.shell, t.cmd); err != nil {
		err = &StartError{Err: err}
		printErr(err)
		return buf.String(), bufOut.String(), bufErr.String(), err
	}

	// Copy over commands STDOUT.
	wg.Add(1)
	go func(client Client) {
		defer wg.Done()
		var err error

		if register == "" {
			if t.print != "stderr" {
				if prefix != "" {
					_, err = io.Copy(stdout, core.NewPrefixer(client.Stdout(i), prefix))
				} else {
					_, err = io.Copy(stdout, client.Stdout(i))
				}
			}
		} else {
			if t.print != "stderr" {
				mw := io.MultiWriter(buf, bufOut)
				r := io.TeeReader(client.Stdout(i), mw)
				if prefix != "" {
					_, err = io.Copy(stdout, core.NewPrefixer(r, prefix))
				} else {
					_, err = io.Copy(stdout, r)
				}
			} else {
				mw := io.MultiWriter(buf, bufOut)
				r := io.TeeReader(client.Stdout(i), mw)
				_, err = io.Copy(mw, r)
			}
		}

		if err != nil && err != io.EOF {
			_, _ = fmt.Fprintf(stderr, "%v", err)
		}
	}(t.client)

	// Copy over tasks's STDERR.
	wg.Add(1)
	go func(client Client) {
		defer wg.Done()
		var err error

		if register == "" {
			if t.print != "stdout" {
				if prefix != "" {
					_, err = io.Copy(stderr, core.NewPrefixer(client.Stderr(i), prefix))
				} else {
					_, err = io.Copy(stderr, client.Stderr(i))
				}
			}
		} else {
			if t.print != "stdout" {
				mw := io.MultiWriter(buf, bufErr)
				r := io.TeeReader(client.Stderr(i), mw)
				if prefix != "" {
					_, err = io.Copy(stderr, core.NewPrefixer(r, prefix))
				} else {
					_, err = io.Copy(stderr, r)
				}
			} else {
				mw := io.MultiWriter(buf, bufErr)
				r := io.TeeReader(client.Stderr(i), mw)
				_, err = io.Copy(mw, r)
			}
		}

		if err != nil && err != io.EOF {
			_, _ = fmt.Fprintf(stderr, "%v", err)
		}
	}(t.client)

	wg.Wait()

	if err := t.client.Wait(i); err != nil {
		printErr(err)
		return buf.String(), bufOut.String(), bufErr.String(), err
	}

	return buf.String(), bufOut.String(), bufErr.String(), nil
}

func printTaskHeaderTUI(i int, numTasks int, name string, desc string, ts dao.Text, w io.Writer) error {
	data := HeaderData{
		Name:     name,
		Desc:     desc,
		Index:    i + 1,
		NumTasks: numTasks,
	}
	header, err := headerTemplate(ts.Header, data)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintln(w, header)

	return nil
}

func printCmdTUI(prefix string, cmd string, w io.Writer) {
	scanner := bufio.NewScanner(strings.NewReader(cmd))
	for scanner.Scan() {
		_, _ = fmt.Fprintf(w, "%s%s\n", prefix, scanner.Text())
	}
}
