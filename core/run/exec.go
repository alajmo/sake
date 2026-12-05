package run

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jedib0t/go-pretty/v6/text"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/print"
)

type Run struct {
	LocalClients       map[string]Client
	RemoteClients      map[string]Client
	Servers            []dao.Server
	UnreachableServers []dao.Server
	Task               *dao.Task
	Config             dao.Config

	// Commands that failed to start when no table is printed (output: none),
	// shown after the report so the error isn't lost
	startErrors   []startError
	startErrorsMu sync.Mutex

	// Guards the register maps, as commands on the same server can run at the
	// same time (strategy free)
	registerMu sync.Mutex

	// NoPrompt never asks on the terminal, for the TUI, which owns it. A server
	// with an unknown host key, or an identity file that needs a passphrase,
	// is unreachable instead.
	NoPrompt bool

	// OwnProcessGroups starts local commands in their own process group (and
	// session, without a terminal), for the TUI, whose raw terminal doesn't send
	// them Ctrl-C. StopLocalCommands stops them, with the processes they started.
	OwnProcessGroups bool

	// Canceler cancels the run from another goroutine, with OwnProcessGroups
	// [optional]
	Canceler *Canceler
}

type startError struct {
	serverIndex int
	cmdIndex    int
	msg         string
}

// addStartError records that command cmdIndex failed to start on server
// serverIndex.
func (run *Run) addStartError(serverIndex int, cmdIndex int, server string, cmd string, err error) {
	run.startErrorsMu.Lock()
	defer run.startErrorsMu.Unlock()
	run.startErrors = append(run.startErrors, startError{
		serverIndex: serverIndex,
		cmdIndex:    cmdIndex,
		msg:         fmt.Sprintf("%s | %s: %v", server, cmd, err),
	})
}

// printStartErrors prints the commands that failed to start, in server and
// command order, see addStartError.
func (run *Run) printStartErrors() {
	run.startErrorsMu.Lock()
	defer run.startErrorsMu.Unlock()
	slices.SortFunc(run.startErrors, func(a, b startError) int {
		return cmp.Or(cmp.Compare(a.serverIndex, b.serverIndex), cmp.Compare(a.cmdIndex, b.cmdIndex))
	})
	for _, e := range run.startErrors {
		fmt.Fprintf(os.Stderr, "%s: %s\n", text.FgRed.Sprintf("error"), e.msg)
	}
}

type TaskContext struct {
	rIndex int
	cIndex int
	client Client
	dryRun bool
	tty    bool
	print  string

	desc     string
	name     string
	env      []string
	workDir  string
	shell    string
	cmd      string
	numTasks int
}

func (run *Run) RunTask(
	userArgs []string,
	runFlags *core.RunFlags,
	setRunFlags *core.SetRunFlags,
) error {
	servers := run.Servers
	task := run.Task

	err := run.SetKnownHostsFile(runFlags.KnownHostsFile)
	if err != nil {
		return err
	}

	configEnv, err := dao.EvaluateEnv(run.Config.Envs)
	if err != nil {
		return err
	}

	err = run.ParseTask(configEnv, userArgs, runFlags, setRunFlags)
	if err != nil {
		return err
	}
	run.CheckTaskNoColor()

	errConnects, err := ParseServers(run.Config.SSHConfigFile, &run.Servers, runFlags, run.Task.Spec.Order)
	if err != nil {
		return err
	}

	if len(errConnects) > 0 {
		parseOutput := dao.TableOutput{
			Headers: []string{"server", "host", "user", "port", "error"},
			Rows:    []dao.Row{},
		}

		for _, u := range errConnects {
			parseOutput.Rows = append(parseOutput.Rows, dao.Row{Columns: []string{u.Name, u.Host, u.User, strconv.Itoa(int(u.Port)), u.Reason}})
		}

		options := print.PrintTableOptions{
			Theme:            task.Theme,
			OmitEmptyRows:    task.Spec.OmitEmptyRows,
			OmitEmptyColumns: false,
			Output:           task.Spec.Output,
			Title:            "Parse Errors",
		}
		err = print.PrintTable(parseOutput.Rows, options, parseOutput.Headers, []string{}, true, true)
		if err != nil {
			return err
		}

		return &core.ExecError{Err: errors.New("parse Error"), ExitCode: 4}
	}

	// Remote + Local clients
	numClients := len(servers) * 2
	clientCh := make(chan Client, numClients)
	errCh := make(chan ErrConnect, numClients)

	errConnect, err := run.SetClients(task, runFlags, numClients, clientCh, errCh)
	if err != nil {
		return err
	}

	if len(errConnect) > 0 {
		unreachableOutput := dao.TableOutput{
			Headers: []string{"server", "host", "user", "port", "error"},
			Rows:    []dao.Row{},
		}

		for _, u := range errConnect {
			unreachableOutput.Rows = append(unreachableOutput.Rows, dao.Row{Columns: []string{u.Name, u.Host, u.User, strconv.Itoa(int(u.Port)), u.Reason}})
		}

		options := print.PrintTableOptions{
			Theme:            task.Theme,
			OmitEmptyRows:    task.Spec.OmitEmptyRows,
			OmitEmptyColumns: false,
			Output:           "table",
			Title:            "\nUnreachable Hosts\n",
		}
		err := print.PrintTable(unreachableOutput.Rows, options, unreachableOutput.Headers, []string{}, true, true)
		if err != nil {
			return err
		}

		if !task.Spec.IgnoreUnreachable {
			return &core.ExecError{Err: err, ExitCode: 4}
		}
	}

	// Get reachable servers
	var reachableServers []dao.Server
	var unreachableServers []dao.Server
	for _, server := range servers {
		if server.Local {
			reachableServers = append(reachableServers, server)
			continue
		}

		_, reachable := run.RemoteClients[server.Name]
		if reachable {
			reachableServers = append(reachableServers, server)
		} else {
			unreachableServers = append(unreachableServers, server)
		}
	}
	run.Servers = reachableServers
	run.UnreachableServers = unreachableServers

	// Describe task
	if task.Spec.Describe {
		PrintHeader("TASK DESCRIPTION ", run.Task.Theme.Text, false)
		print.PrintTaskBlock([]dao.Task{*task})
	}

	// Describe Servers
	if task.Spec.ListHosts {
		PrintHeader("HOSTS ", run.Task.Theme.Text, false)
		err := print.PrintServerList(servers)
		if err != nil {
			return err
		}
	}

	// The spec has the --confirm flag merged in (ParseTask)
	if run.Task.Spec.Confirm && !confirmExecute(run.Task.Name) {
		return nil
	}

	switch task.Spec.Output {
	case "table", "table-1", "table-2", "table-3", "table-4", "html", "markdown", "json", "csv", "none":
		spinner := core.GetSpinner()
		if !task.Spec.Silent && !task.Spec.Step && !task.Spec.Confirm {
			spinner.Start(" Running", 500)
		}

		data, reportData, derr := run.Table(runFlags.DryRun, os.Stderr)
		options := print.PrintTableOptions{
			Theme:            task.Theme,
			OmitEmptyRows:    task.Spec.OmitEmptyRows,
			OmitEmptyColumns: task.Spec.OmitEmptyColumns,
			Output:           task.Spec.Output,
			Resource:         "task",
		}
		run.CleanupClients()
		if !task.Spec.Silent && !task.Spec.Step && !task.Spec.Confirm {
			spinner.Stop()
		}

		if len(run.Servers) > 0 && task.Spec.Output != "none" {
			if strings.Contains(task.Spec.Output, "table") {
				PrintHeader("TASKS ", run.Task.Theme.Text, true)
			}

			err = print.PrintTable(data.Rows, options, data.Headers, []string{}, false, false)
			if err != nil {
				return err
			}
		}

		err := print.PrintReport(&run.Task.Theme, reportData, task.Spec)
		if err != nil {
			return err
		}

		run.printStartErrors()

		if derr != nil {
			return derr
		}
	default:
		if (len(run.Servers) > 0 && len(run.Task.Tasks) > 1) || run.Task.Spec.Strategy != "linear" {
			PrintHeader("TASKS ", run.Task.Theme.Text, true)
		} else {
			fmt.Println()
		}

		reportData, derr := run.Text(runFlags.DryRun, os.Stdout, os.Stderr)

		run.CleanupClients()

		err = print.PrintReport(&run.Task.Theme, reportData, task.Spec)
		if err != nil {
			return err
		}

		if derr != nil {
			return derr
		}
	}

	if task.Attach {
		server, err := dao.GetFirstRemoteServer(servers)
		if err != nil {
			return err
		}

		return SSHToServer(server, run.Config.DisableVerifyHost, run.Config.KnownHostsFile)
	}

	return nil
}

type Signers struct {
	agents     map[string][]ssh.Signer   // server name -> the keys of its ssh-agent
	agentKeys  map[string]ssh.Signer     // server name -> its agent's key for its identity file
	bastions   map[string][][]ssh.Signer // server name -> the keys of each bastion's ssh-agent
	identities map[string]ssh.Signer     // identityFile -> signer
	passwords  map[string]ssh.AuthMethod // password -> signer
}

// SetClients establishes connection to server
func (run *Run) SetClients(
	task *dao.Task,
	runFlags *core.RunFlags,
	numChannels int,
	clientCh chan Client,
	errCh chan ErrConnect,
) ([]ErrConnect, error) {
	createLocalClient := func(strategy string, numTasks int, server dao.Server, wg *sync.WaitGroup) {
		defer wg.Done()

		local := &LocalhostClient{
			Name:            server.Name,
			User:            server.User,
			Host:            server.Host,
			OwnProcessGroup: run.OwnProcessGroups,
			Canceler:        run.Canceler,
		}

		switch strategy {
		case "free":
			for i := 0; i < numTasks; i++ {
				local.Sessions = append(local.Sessions, LocalSession{})
			}
		default:
			local.Sessions = append(local.Sessions, LocalSession{})
		}

		clientCh <- local
	}

	createRemoteClient := func(
		strategy string,
		numTasks int,
		authMethod []ssh.AuthMethod,
		bastionAuth [][]ssh.AuthMethod,
		server dao.Server,
		wg *sync.WaitGroup,
		mu *sync.Mutex,
	) {
		defer wg.Done()

		remote := &SSHClient{
			Name:       server.Name,
			User:       server.User,
			Host:       server.Host,
			Port:       server.Port,
			AuthMethod: authMethod,
			NoPrompt:   run.NoPrompt,
		}
		switch strategy {
		case "free":
			for i := 0; i < numTasks; i++ {
				remote.Sessions = append(remote.Sessions, SSHSession{})
			}
		default:
			remote.Sessions = append(remote.Sessions, SSHSession{})
		}

		// The bastions connected so far, closed if connecting fails, and else
		// with the remote client
		var bastions []*SSHClient
		closeBastions := func() {
			for i := len(bastions) - 1; i >= 0; i-- {
				_ = bastions[i].conn.Close()
			}
		}

		// A bastion that fails makes the server unreachable, so it's listed
		// under the server, with the bastion in the reason
		bastionErr := func(bastion *SSHClient, err *ErrConnect) ErrConnect {
			return ErrConnect{
				Name:   server.Name,
				User:   server.User,
				Host:   server.Host,
				Port:   server.Port,
				Reason: fmt.Sprintf("bastion %s: %s", net.JoinHostPort(bastion.Host, fmt.Sprint(bastion.Port)), err.Reason),
			}
		}

		// Canceling the run closes a bastion's connection, which ends the
		// connections made through it, also one still being made. If it's
		// already canceled, the server is unreachable.
		keepBastion := func(bastion *SSHClient) bool {
			closeConn := func() { _ = bastion.conn.Close() }
			if _, err := run.Canceler.start(func() error { return nil }, closeConn); err != nil {
				closeBastions()
				errCh <- ErrConnect{Name: server.Name, User: server.User, Host: server.Host, Port: server.Port, Reason: err.Error()}
				return false
			}
			return true
		}

		dial := run.Canceler.dialSSH()
		for i, bastionServer := range server.Bastions {
			bastion := &SSHClient{
				Name:       "Bastion",
				Host:       bastionServer.Host,
				User:       bastionServer.User,
				Port:       bastionServer.Port,
				AuthMethod: bastionAuth[i],
				NoPrompt:   run.NoPrompt,
			}
			if err := bastion.Connect(dial, run.Config.DisableVerifyHost, run.Config.KnownHostsFile, run.Config.DefaultTimeout, mu); err != nil {
				closeBastions()
				errCh <- bastionErr(bastion, err)
				return
			}
			// Through other bastions, closing the TCP connection means closing
			// the first bastion's
			if len(bastions) > 0 {
				bastion.closeTransport = bastions[0].transportCloser()
			}
			bastions = append(bastions, bastion)
			if !keepBastion(bastion) {
				return
			}
			dial = bastion.DialThrough
		}

		if err := remote.Connect(dial, run.Config.DisableVerifyHost, run.Config.KnownHostsFile, run.Config.DefaultTimeout, mu); err != nil {
			closeBastions()
			errCh <- *err
			return
		}
		remote.bastions = bastions

		// Canceling the run closes the connection, which ends its commands.
		// If it's already canceled, the server is unreachable.
		closeConn := func() { _ = remote.conn.Close() }
		if _, err := run.Canceler.start(func() error { return nil }, closeConn); err != nil {
			closeConn()
			closeBastions()
			errCh <- ErrConnect{Name: server.Name, User: server.User, Host: server.Host, Port: server.Port, Reason: err.Error()}
			return
		}

		clientCh <- remote
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	signers := Signers{
		agents:     make(map[string][]ssh.Signer),
		agentKeys:  make(map[string]ssh.Signer),
		bastions:   make(map[string][][]ssh.Signer),
		identities: make(map[string]ssh.Signer),
		passwords:  make(map[string]ssh.AuthMethod),
	}

	var noSigner []ErrConnect
	skipRemote := make(map[string]bool)
	passphraseErrs := make(map[string]error)

	// Each remote server uses the ssh-agent its IdentityAgent names, or the
	// one at SSH_AUTH_SOCK. An agent is opened once, only if a remote server
	// uses it. Returning waits for the connections, so the agents are done
	// signing when they're closed.
	agentKeys := make(map[string][]ssh.Signer) // socket -> keys
	agentErrs := make(map[string]error)        // socket -> why it can't be used
	serverAgentErrs := make(map[string]error)  // server name -> why its agent can't be used
	var closeAgents []func()
	defer func() {
		for _, closeAgent := range closeAgents {
			closeAgent()
		}
	}()
	openAgent := func(target dao.Server) ([]ssh.Signer, error) {
		sock, err := agentSocket(target)
		if err != nil || sock == "" {
			return nil, err
		}
		if _, opened := agentKeys[sock]; !opened && agentErrs[sock] == nil {
			keys, closeAgent, dialErr := getAgentSigners(sock, time.Duration(run.Config.DefaultTimeout)*time.Second)
			if dialErr != nil {
				agentErrs[sock] = fmt.Errorf("ssh-agent: %w", dialErr)
			} else {
				closeAgents = append(closeAgents, closeAgent)
				agentKeys[sock] = keys
			}
		}
		return agentKeys[sock], agentErrs[sock]
	}
	for _, server := range run.Servers {
		if server.Local {
			continue
		}
		var err error
		signers.agents[server.Name], err = openAgent(server)

		// A bastion uses the agent of its own host in the ssh config, as
		// with ssh, and it can't connect without it if the server has no
		// identity file or password, which the bastions also use
		for _, bastion := range server.Bastions {
			keys, bastionErr := openAgent(dao.Server{Host: bastion.Host, User: bastion.User, Port: bastion.Port, IdentityAgent: bastion.IdentityAgent})
			signers.bastions[server.Name] = append(signers.bastions[server.Name], keys)
			if bastionErr != nil && err == nil {
				err = fmt.Errorf("bastion %s: %w", net.JoinHostPort(bastion.Host, fmt.Sprint(bastion.Port)), bastionErr)
			}
		}

		if err != nil {
			serverAgentErrs[server.Name] = err
		}

		// Without its agent a server still connects with its identity file
		// or password, as with ssh. With neither, it's unreachable, and the
		// other servers still run.
		if err != nil && server.IdentityFile == nil && server.Password == nil {
			skipRemote[server.Name] = true
			noSigner = append(noSigner, ErrConnect{
				Name:   server.Name,
				User:   server.User,
				Host:   server.Host,
				Port:   server.Port,
				Reason: err.Error(),
			})
		}
	}

	// With NoPrompt, a server whose identity file needs a passphrase connects
	// with the ssh-agent's keys, as the key may be there (it's only matched by
	// the .pub file next to it). Without agent keys it's unreachable, and the
	// other servers still run.
	for _, server := range run.Servers {
		// A local server doesn't connect over SSH, so it needs no key or
		// password, and asking for its key's passphrase would only be in the way
		if server.Local {
			continue
		}

		err := populateSigners(run.Canceler.Context(), server, &signers, run.NoPrompt)
		var passErr *PassphraseError
		if errors.As(err, &passErr) {
			if len(signers.agents[server.Name]) > 0 {
				passphraseErrs[server.Name] = err
				continue
			}
			reason := err.Error()
			if agentErr := serverAgentErrs[server.Name]; agentErr != nil {
				reason += "; " + agentErr.Error()
			}
			skipRemote[server.Name] = true
			noSigner = append(noSigner, ErrConnect{
				Name:   server.Name,
				User:   server.User,
				Host:   server.Host,
				Port:   server.Port,
				Reason: reason,
			})
			continue
		}
		if err != nil {
			return []ErrConnect{}, err
		}
	}

	// TODO: Dont create remote clients if task is set to local
	for _, server := range run.Servers {
		wg.Add(1)
		go createLocalClient(task.Spec.Strategy, len(task.Tasks), server, &wg)
		if !server.Local && !skipRemote[server.Name] {
			wg.Add(1)
			authMethods := getAuthMethod(server, &signers, signers.agents[server.Name])
			var bastionAuth [][]ssh.AuthMethod
			for _, keys := range signers.bastions[server.Name] {
				bastionAuth = append(bastionAuth, getAuthMethod(server, &signers, keys))
			}
			go createRemoteClient(task.Spec.Strategy, len(task.Tasks), authMethods, bastionAuth, server, &wg, &mu)
		}
	}
	wg.Wait()

	close(clientCh)
	close(errCh)

	localCLients := make(map[string]Client, numChannels/2)
	remoteClients := make(map[string]Client, numChannels/2)
	for client := range clientCh {
		switch client.(type) {
		case *SSHClient:
			remoteClients[client.GetName()] = client
		case *LocalhostClient:
			localCLients[client.GetName()] = client
		}
	}

	run.LocalClients = localCLients
	run.RemoteClients = remoteClients

	unreachable := noSigner
	for err := range errCh {
		// The agent's keys didn't work, the key that needs a passphrase may have
		if passErr, ok := passphraseErrs[err.Name]; ok {
			err.Reason = fmt.Sprintf("%s; %s", err.Reason, passErr)
		}
		// The server connected without its agent, which may have the key
		if agentErr, ok := serverAgentErrs[err.Name]; ok {
			err.Reason = fmt.Sprintf("%s; %s", err.Reason, agentErr)
		}
		unreachable = append(unreachable, err)
	}

	return unreachable, nil
}

// hostNameAsWritten returns the host as written in sake or the ssh config if
// the HostName is that host in another case: the ssh config gives a Host
// section without a HostName its name in lower case
func hostNameAsWritten(hostName, host string) string {
	if strings.EqualFold(hostName, host) {
		return host
	}
	return hostName
}

func (run *Run) CleanupClients() {
	clients := run.RemoteClients

	// Close remote connections
	for _, c := range clients {
		if remote, ok := c.(*SSHClient); ok {
			for i := range c.(*SSHClient).Sessions {
				_ = remote.Close(i)
			}
		}
	}
}

// ParseServers resolves host, port, proxyjump in user ssh config
func ParseServers(
	sshConfigFile *string,
	servers *[]dao.Server,
	runFlags *core.RunFlags,
	order string,
) ([]ErrConnect, error) {
	dao.SortServers(order, servers)

	if runFlags.IdentityFile != "" {
		for i := range *servers {
			(*servers)[i].IdentityFile = &runFlags.IdentityFile
		}
	}

	if runFlags.User != "" {
		for i := range *servers {
			(*servers)[i].User = runFlags.User
		}
	}

	if runFlags.Password != "" {
		for i := range *servers {
			(*servers)[i].Password = &runFlags.Password
		}
	}

	if sshConfigFile == nil {
		return nil, nil
	}

	sshConfig, err := core.ParseSSHConfig(*sshConfigFile)
	if err != nil {
		return nil, err
	}
	cfg := sshConfig.Host

	var errConnects []ErrConnect
	for i := range *servers {
		serv := cfg((*servers)[i].Host)
		// The bastions are resolved in place below, and the slice may be
		// shared, like with the config across the tasks of a run
		(*servers)[i].Bastions = slices.Clone((*servers)[i].Bastions)
		// Looked up by the host as written, before HostName replaces it, as
		// ssh matches Host sections, and by the HostName and user, which
		// Match host and Match user match
		(*servers)[i].IdentityAgent = sshConfig.IdentityAgentFor(core.SSHTarget{
			Host:     (*servers)[i].Host,
			HostName: serv.HostName,
			User:     cmp.Or(runFlags.User, serv.User, (*servers)[i].User),
		})
		// Bastion resolve, for instance, host: server-1 has an entry in ssh config
		// that has ProxyJump, ProxyJump alias or if in sake it has a bastion: server-1
		//  1. proxyjump alias
		//	2. proxyjump
		//	3. bastion alias, in this case we need to handle multiple bastions
		// In-case sake has bastions defined, then skip resolving
		// TODO: Refactor this part
		if proxyJump := serv.ProxyJump; proxyJump != "" && len((*servers)[i].Bastions) == 0 {
			if hostName := cfg(proxyJump).HostName; hostName != "" {
				// 1. proxyjump alias
				bastionHost := hostNameAsWritten(hostName, proxyJump)
				bastionPort := (*servers)[i].Port
				bastionUser := (*servers)[i].User
				port := cfg(proxyJump).Port
				if port != "" {
					p, err := strconv.ParseUint(port, 10, 16)
					if err != nil {
						errConnect := &ErrConnect{
							Name:   (*servers)[i].Name,
							User:   (*servers)[i].User,
							Host:   (*servers)[i].Host,
							Port:   (*servers)[i].Port,
							Reason: err.Error(),
						}
						errConnects = append(errConnects, *errConnect)
						continue
					}
					bastionPort = uint16(p)
				}

				user := cfg(proxyJump).User
				if user != "" {
					bastionUser = user
				}

				bastion := dao.Bastion{
					Host: bastionHost,
					User: bastionUser,
					Port: bastionPort,
					// The bastion's own agent, as with ssh
					IdentityAgent: sshConfig.IdentityAgentFor(core.SSHTarget{Host: proxyJump, HostName: hostName, User: bastionUser}),
				}

				(*servers)[i].Bastions = append((*servers)[i].Bastions, bastion)
			} else {
				// 2. proxyjump

				for _, proxy := range strings.Split(proxyJump, ",") {
					user, host, port, err := core.ParseHostName(proxy, (*servers)[i].User, (*servers)[i].Port)
					if err != nil {
						errConnect := &ErrConnect{
							Name:   (*servers)[i].Name,
							User:   (*servers)[i].User,
							Host:   (*servers)[i].Host,
							Port:   (*servers)[i].Port,
							Reason: err.Error(),
						}
						errConnects = append(errConnects, *errConnect)
						continue
					}

					bastion := dao.Bastion{
						Host:          host,
						User:          user,
						Port:          port,
						IdentityAgent: sshConfig.IdentityAgentFor(core.SSHTarget{Host: host, HostName: cfg(host).HostName, User: cmp.Or(cfg(host).User, user)}),
					}
					(*servers)[i].Bastions = append((*servers)[i].Bastions, bastion)
				}
			}
		} else {
			// 3. bastion alias
			for j, bastion := range (*servers)[i].Bastions {
				// The bastion's own agent, as with ssh, by its host as written
				(*servers)[i].Bastions[j].IdentityAgent = sshConfig.IdentityAgentFor(core.SSHTarget{
					Host:     bastion.Host,
					HostName: cfg(bastion.Host).HostName,
					User:     cmp.Or(cfg(bastion.Host).User, bastion.User),
				})
				if bastionHost := cfg(bastion.Host).HostName; bastionHost != "" {
					bastionPort := (*servers)[i].Port
					bastionUser := (*servers)[i].User
					if cfg(bastion.Host).Port != "" {
						p, err := strconv.ParseUint(cfg(bastion.Host).Port, 10, 16)
						if err != nil {
							errConnect := &ErrConnect{
								Name:   (*servers)[i].Name,
								User:   (*servers)[i].User,
								Host:   (*servers)[i].Host,
								Port:   (*servers)[i].Port,
								Reason: err.Error(),
							}
							errConnects = append(errConnects, *errConnect)
							continue
						}
						bastionPort = uint16(p)
					}

					if cfg(bastion.Host).User != "" {
						bastionUser = cfg(bastion.Host).User
					}

					(*servers)[i].Bastions[j].Host = hostNameAsWritten(bastionHost, bastion.Host)
					(*servers)[i].Bastions[j].User = bastionUser
					(*servers)[i].Bastions[j].Port = bastionPort
				}
			}
		}

		// IdentityFile, unless --identity-file sets it, as ssh -i wins over
		// the ssh config
		if len(serv.IdentityFiles) > 0 && runFlags.IdentityFile == "" {
			iFile, err := core.ExpandPath(serv.IdentityFiles[0])
			if err != nil {
				errConnect := &ErrConnect{
					Name:   (*servers)[i].Name,
					User:   (*servers)[i].User,
					Host:   (*servers)[i].Host,
					Port:   (*servers)[i].Port,
					Reason: err.Error(),
				}
				errConnects = append(errConnects, *errConnect)
				continue
			}

			(*servers)[i].IdentityFile = &iFile

			// TODO: Update PubFile as well
			if _, err := os.Stat(*(*servers)[i].IdentityFile); errors.Is(err, os.ErrNotExist) {
				errConnect := &ErrConnect{
					Name:   (*servers)[i].Name,
					User:   (*servers)[i].User,
					Host:   (*servers)[i].Host,
					Port:   (*servers)[i].Port,
					Reason: err.Error(),
				}
				errConnects = append(errConnects, *errConnect)
				continue
			}

			pubFile := *(*servers)[i].IdentityFile + ".pub"
			if _, err := os.Stat(pubFile); errors.Is(err, os.ErrNotExist) {
				errConnect := &ErrConnect{
					Name:   (*servers)[i].Name,
					User:   (*servers)[i].User,
					Host:   (*servers)[i].Host,
					Port:   (*servers)[i].Port,
					Reason: err.Error(),
				}
				errConnects = append(errConnects, *errConnect)
				continue
			} else {
				(*servers)[i].PubFile = &pubFile
			}
		}

		// HostName
		host := serv.HostName
		if host != "" {
			(*servers)[i].Host = hostNameAsWritten(host, (*servers)[i].Host)
		}

		// User, unless --user sets it, as ssh -l wins over the ssh config
		user := serv.User
		if user != "" && runFlags.User == "" {
			(*servers)[i].User = user
		}

		// Port
		port := serv.Port
		if port != "" {
			p, err := strconv.ParseUint(port, 10, 16)
			if err != nil {
				errConnect := &ErrConnect{
					Name:   (*servers)[i].Name,
					User:   (*servers)[i].User,
					Host:   (*servers)[i].Host,
					Port:   (*servers)[i].Port,
					Reason: err.Error(),
				}
				errConnects = append(errConnects, *errConnect)
				continue
			}
			(*servers)[i].Port = uint16(p)
		}
	}

	return errConnects, err
}

func (run *Run) ParseTask(
	configEnv []string,
	userArgs []string,
	runFlags *core.RunFlags,
	setRunFlags *core.SetRunFlags,
) error {
	// The flag replaces the task's own theme only when it's given, as it
	// defaults to the default theme
	if setRunFlags.Theme {
		theme, err := run.Config.GetTheme(runFlags.Theme)
		if err != nil {
			return err
		}

		run.Task.Theme = *theme
	}

	if runFlags.Spec != "" {
		spec, err := run.Config.GetSpec(runFlags.Spec)
		if err != nil {
			return err
		}
		run.Task.Spec = *spec
	}

	if setRunFlags.Forks {
		run.Task.Spec.Forks = runFlags.Forks
	}

	if setRunFlags.Batch { // Flag
		run.Task.Spec.Batch = runFlags.Batch
	} else if setRunFlags.BatchP { // Flag
		tot := float64(len(run.Servers))
		percentage := float64(runFlags.BatchP) / float64(100)
		batch := uint32(math.Floor(percentage * tot))

		if batch > 0 {
			run.Task.Spec.Batch = batch
		} else {
			run.Task.Spec.Batch = 1
		}
	} else { // Spec
		if run.Task.Spec.Batch == 0 && run.Task.Spec.BatchP == 0 {
			run.Task.Spec.Batch = uint32(len(run.Servers))
		} else if run.Task.Spec.BatchP > 0 {
			tot := float64(len(run.Servers))
			percentage := float64(run.Task.Spec.BatchP) / float64(100)
			batch := uint32(math.Floor(percentage * tot))

			if batch > 0 {
				run.Task.Spec.Batch = batch
			} else {
				run.Task.Spec.Batch = 1
			}
		}
	}

	if setRunFlags.Order {
		run.Task.Spec.Order = runFlags.Order
	}

	// Report
	if setRunFlags.Report {
		run.Task.Spec.Report = runFlags.Report
	}

	// Update describe property if user flag is provided
	if setRunFlags.Describe {
		run.Task.Spec.Describe = runFlags.Describe
	}

	// Update describe property if user flag is provided
	if setRunFlags.ListHosts {
		run.Task.Spec.ListHosts = runFlags.ListHosts
	}

	// Update describe property if user flag is provided
	if setRunFlags.Silent {
		run.Task.Spec.Silent = runFlags.Silent
	}

	// Update describe property if user flag is provided
	if setRunFlags.Attach {
		run.Task.Attach = runFlags.Attach
	}

	// Update strategy property if user flag is provided
	if runFlags.Strategy != "" {
		run.Task.Spec.Strategy = runFlags.Strategy
	}

	// Update output property if user flag is provided
	if runFlags.Output != "" {
		run.Task.Spec.Output = runFlags.Output
	}

	if runFlags.Print != "" {
		run.Task.Spec.Print = runFlags.Print
	}

	// Omit empty row
	if setRunFlags.OmitEmptyRows {
		run.Task.Spec.OmitEmptyRows = runFlags.OmitEmptyRows
	}

	// Omit empty column
	if setRunFlags.OmitEmptyColumns {
		run.Task.Spec.OmitEmptyColumns = runFlags.OmitEmptyColumns
	}

	// If AnyErrorsFatal flag is set to true, then tasks execution will stop if error is encountered for all servers
	if setRunFlags.AnyErrorsFatal {
		run.Task.Spec.AnyErrorsFatal = runFlags.AnyErrorsFatal

		if run.Task.Spec.AnyErrorsFatal {
			run.Task.Spec.MaxFailPercentage = 0
		} else {
			run.Task.Spec.MaxFailPercentage = 100
		}
	}

	if run.Task.Spec.AnyErrorsFatal {
		run.Task.Spec.MaxFailPercentage = 0
	}

	// If IgnoreErrors flag is set to true, then tasks will run regardless of error
	if setRunFlags.IgnoreErrors {
		run.Task.Spec.IgnoreErrors = runFlags.IgnoreErrors
	}

	// If IgnoreErrors flag is set to true, then tasks will run regardless of error
	if setRunFlags.IgnoreUnreachable {
		run.Task.Spec.IgnoreUnreachable = runFlags.IgnoreUnreachable
	}

	// If tty flag is set to true, then update task
	if setRunFlags.TTY {
		run.Task.TTY = runFlags.TTY
	}

	// Confirm
	if setRunFlags.Confirm {
		run.Task.Spec.Confirm = runFlags.Confirm
	}

	if setRunFlags.Step {
		run.Task.Spec.Step = runFlags.Step
	}

	// Update sub-commands
	for j := range run.Task.Tasks {

		// If command name is not set, set one
		if run.Task.Tasks[j].Name == "" {
			run.Task.Tasks[j].Name = fmt.Sprintf("task-%d", j)
		}

		// If local flag is set to true, then cmd will run locally instead of on remote server
		if setRunFlags.Local {
			run.Task.Tasks[j].Local = runFlags.Local
		}

		// The runners read tty from each command, so the flag has to be copied
		// to them, as local is
		if setRunFlags.TTY {
			run.Task.Tasks[j].TTY = runFlags.TTY
		}

		envs, err := dao.ParseTaskEnvContext(run.Canceler.Context(), run.Task.Tasks[j].Envs, userArgs, run.Task.Envs, configEnv)
		if err != nil {
			return err
		}
		run.Task.Tasks[j].Envs = envs
	}

	run.ParseTaskTarget(runFlags, setRunFlags)

	if setRunFlags.Verbose || run.Task.Spec.Verbose {
		run.Task.Spec.Describe = true
		run.Task.Spec.ListHosts = true
		run.Task.Spec.Report = []string{"all"}
	}

	return nil
}

func (run *Run) ParseTaskTarget(
	runFlags *core.RunFlags,
	setRunFlags *core.SetRunFlags,
) {
	if setRunFlags.All {
		run.Task.Target.All = runFlags.All
	}
	if setRunFlags.Servers {
		run.Task.Target.Servers = runFlags.Servers
	}
	if setRunFlags.Tags {
		run.Task.Target.Tags = runFlags.Tags
	}
	if setRunFlags.Regex {
		run.Task.Target.Regex = runFlags.Regex
	}
	if setRunFlags.Invert {
		run.Task.Target.Invert = runFlags.Invert
	}
	if setRunFlags.Limit {
		run.Task.Target.Limit = runFlags.Limit
	}
	if setRunFlags.LimitP {
		run.Task.Target.LimitP = runFlags.LimitP
	}
}

func (run *Run) CheckTaskNoColor() {
	for _, env := range run.Task.Envs {
		name := strings.Split(env, "=")[0]
		if name == "NO_COLOR" {
			text.DisableColors()
		}
	}
}

// SetKnownHostsFile sets the known hosts file from the flag, or else the
// SAKE_KNOWN_HOSTS_FILE environment variable, or keeps the config's
func (run *Run) SetKnownHostsFile(knownHostsFileFlag string) error {
	run.Config.KnownHostsFile = KnownHostsFile(knownHostsFileFlag, run.Config.KnownHostsFile)
	return nil
}

// KnownHostsFile returns the known hosts file a run uses: the flag's, else
// the SAKE_KNOWN_HOSTS_FILE environment variable's, else the config's
func KnownHostsFile(knownHostsFileFlag string, configKnownHostsFile string) string {
	if knownHostsFileFlag != "" {
		return knownHostsFileFlag
	}
	if value, found := os.LookupEnv("SAKE_KNOWN_HOSTS_FILE"); found {
		return value
	}
	return configKnownHostsFile
}

// getWorkDir returns the directory a command runs in. Commands run on this
// machine (local task or server, or tty) use local_dir, the task's value over
// the server's, and default to the folder of the config defining the task.
// Commands run on a server use remote_dir, the task's value over the server's;
// empty means the remote user's login directory.
func getWorkDir(runsLocally bool, cmd dao.TaskCmd, server dao.Server) string {
	if runsLocally {
		return dao.SelectFirstNonEmpty(cmd.LocalDir, server.ResolvedLocalDir(), cmd.RootDir)
	}

	return dao.SelectFirstNonEmpty(cmd.RemoteDir, server.RemoteDir)
}

func populateSigners(ctx context.Context, server dao.Server, signers *Signers, noPrompt bool) error {
	// If no identity or password provided, return
	if server.IdentityFile == nil && server.Password == nil {
		return nil
	}

	if server.IdentityFile != nil {
		// Check if identity_file already exists
		_, found := signers.identities[*server.IdentityFile]
		if found {
			return nil
		}
	} else if server.Password != nil {
		// Check if password already exists
		_, found := signers.passwords[*server.Password]
		if found {
			return nil
		}
	}

	// Check if exists in ssh-agent
	if server.PubFile != nil {
		fp, err := GetFingerprintPubKey(server)
		if err != nil {
			return err
		}

		// The server signs with its agent's key, so the file isn't loaded.
		// It's kept for the server, not the identity file, as another server
		// with the same identity file can use another agent, or none.
		for _, key := range signers.agents[server.Name] {
			if ssh.FingerprintSHA256(key.PublicKey()) == fp {
				signers.agentKeys[server.Name] = key
				return nil
			}
		}
	}

	// If only password provided -> assume password login
	if server.IdentityFile == nil && server.Password != nil {
		passAuthMethod, err := GetPasswordAuth(ctx, server)
		if err != nil {
			return err
		}
		signers.passwords[*server.Password] = passAuthMethod
		return nil
	} else if server.Password != nil {
		// If identity key + password -> assume password protected, populate and return
		signer, err := GetPasswordIdentitySigner(ctx, server)
		if err != nil {
			return err
		}
		signers.identities[*server.IdentityFile] = signer
		return nil
	} else {
		// If identity key -> try first without passphrase, if passphrase required prompt password, return
		signer, err := GetSigner(*server.IdentityFile, noPrompt)
		if err != nil {
			return err
		}
		signers.identities[*server.IdentityFile] = signer
		return nil
	}
}

// serverKeys returns the keys a server offers: its identity file's key first,
// from its agent or the file, as ssh offers the IdentityFile first, and then
// its agent's other keys. A server ends the login after MaxAuthTries keys (6
// by default), so with many keys in the agent the right one could come too
// late.
func serverKeys(server dao.Server, signers *Signers, agent []ssh.Signer) []ssh.Signer {
	var keys []ssh.Signer
	identityKey, found := signers.agentKeys[server.Name]
	if !found && server.IdentityFile != nil {
		identityKey, found = signers.identities[*server.IdentityFile]
	}
	if found {
		keys = append(keys, identityKey)
	}
	for _, key := range agent {
		if !found || !bytes.Equal(key.PublicKey().Marshal(), identityKey.PublicKey().Marshal()) {
			keys = append(keys, key)
		}
	}
	return keys
}

// getAuthMethod returns how the server, or one of its bastions, with the keys
// of its agent, authenticates
func getAuthMethod(server dao.Server, signers *Signers, agent []ssh.Signer) []ssh.AuthMethod {
	var authMethods []ssh.AuthMethod
	publicKeys := serverKeys(server, signers, agent)

	if len(publicKeys) > 0 {
		authMethods = append(authMethods, ssh.PublicKeys(publicKeys...))
	}

	if server.Password != nil {
		pwSigner, found := signers.passwords[*server.Password]
		if found {
			authMethods = append(authMethods, pwSigner)
		}
	}

	return authMethods
}

func CalcForks(batch int, forks uint32) int {
	if batch < int(forks) {
		return batch
	}
	return int(forks)
}

func confirmExecute(taskName string) bool {
	var mu sync.Mutex

	mu.Lock()

	reader := bufio.NewReader(os.Stdin)

	fmt.Printf("\nPerform task `%s`: (y)es/(n)o: ", taskName)

	a, err := reader.ReadString('\n')
	if err != nil {
		return false
	}

	mu.Unlock()

	return strings.ToLower(strings.TrimSpace(a)) == "yes" || strings.ToLower(strings.TrimSpace(a)) == "y"
}

// TODO: Prompt again when invalid answer
func StepTaskExecute(task string, host string, mu *sync.Mutex) (TaskOption, error) {
	mu.Lock()

	reader := bufio.NewReader(os.Stdin)

	fmt.Printf("Perform task `%s` on host `%s`: (y)es/(n)o/(c)ontinue: ", task, host)

	a, err := reader.ReadString('\n')
	if err != nil {
		return Yes, err
	}

	option := strings.ToLower(strings.TrimSpace(a))
	var value TaskOption

	switch option {
	case "yes", "y":
		value = Yes
	case "no", "n":
		value = No
	case "continue", "c":
		value = Continue
	default:
		value = No
	}

	mu.Unlock()

	return value, nil
}

type TaskOption int

const (
	No = iota
	Yes
	Continue
)
