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
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"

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

	// BecomeCache shares the become passwords between the runs of several tasks,
	// so they're asked for and evaluated once [optional]
	BecomeCache *BecomeCache

	// The password sudo asks for, of the servers that have one, by server name,
	// set by ResolveBecomePasswords
	becomePasswords map[string]string

	// The servers a password was to be asked for, but couldn't be, as the TUI
	// owns the terminal
	becomeCantAsk map[string]bool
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
	become   *Become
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

	// Before anything is printed, and the connections that can ask for input.
	// A dry run runs nothing, so it needs no password.
	if !runFlags.DryRun {
		err = run.ResolveBecomePasswords(runFlags)
		if err != nil {
			return err
		}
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

		return SSHToServer(server, run.Config.DisableVerifyHost, run.Config.KnownHostsFile, derefString(run.Config.SSHConfigFile))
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
		// A ProxyCommand connects to the server, which has no bastions then
		if server.ProxyCommand != "" && len(server.Bastions) == 0 {
			dial = run.Canceler.dialProxyCommand(server)
		}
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
	bastionKeyErrs := make(map[string]error)   // server name -> why a bastion's own key can't be used
	var closeAgents []func()
	defer func() {
		for _, closeAgent := range closeAgents {
			closeAgent()
		}
	}()

	// The distinct agents are opened at once, so agents that don't answer
	// cost one default_timeout together, not one each
	sockets := map[string]bool{}
	for _, server := range run.Servers {
		if server.Local {
			continue
		}
		if sock, err := agentSocket(server); err == nil && sock != "" {
			sockets[sock] = true
		}
		for _, bastion := range server.Bastions {
			if sock, err := agentSocket(dao.Server{Host: bastion.Host, User: bastion.User, Port: bastion.Port, IdentityAgent: bastion.IdentityAgent}); err == nil && sock != "" {
				sockets[sock] = true
			}
		}
	}
	var agentWG sync.WaitGroup
	var agentMu sync.Mutex
	for sock := range sockets {
		agentWG.Add(1)
		go func() {
			defer agentWG.Done()
			keys, closeAgent, dialErr := getAgentSigners(sock, time.Duration(run.Config.DefaultTimeout)*time.Second)
			agentMu.Lock()
			defer agentMu.Unlock()
			if dialErr != nil {
				agentErrs[sock] = fmt.Errorf("ssh-agent: %w", dialErr)
			} else {
				closeAgents = append(closeAgents, closeAgent)
				agentKeys[sock] = keys
			}
		}()
	}
	agentWG.Wait()

	openAgent := func(target dao.Server) ([]ssh.Signer, error) {
		sock, err := agentSocket(target)
		if err != nil || sock == "" {
			return nil, err
		}
		return agentKeys[sock], agentErrs[sock]
	}
	for _, server := range run.Servers {
		if server.Local {
			continue
		}
		// Without its agent a server still connects with its identity file
		// or password, as with ssh. With neither it's unreachable, and the
		// other servers still run.
		var reason error
		ownAuth := server.IdentityFile != nil || server.Password != nil
		unusable := false

		// An agent shared by the server and its bastions is told once
		told := map[error]bool{}

		var err error
		signers.agents[server.Name], err = openAgent(server)
		if err != nil {
			reason = err
			told[err] = true
			unusable = !ownAuth
		}

		// A bastion uses the agent of its own host in the ssh config, as with
		// ssh. Without it, it still connects with its own IdentityFile, or the
		// server's identity file or password, which the bastions also use.
		for _, bastion := range server.Bastions {
			keys, bastionErr := openAgent(dao.Server{Host: bastion.Host, User: bastion.User, Port: bastion.Port, IdentityAgent: bastion.IdentityAgent})
			signers.bastions[server.Name] = append(signers.bastions[server.Name], keys)
			if bastionErr != nil {
				if !told[bastionErr] {
					told[bastionErr] = true
					reason = appendReason(reason, fmt.Errorf("bastion %s: %w", net.JoinHostPort(bastion.Host, fmt.Sprint(bastion.Port)), bastionErr))
				}
				if bastion.IdentityFile == nil && !ownAuth {
					unusable = true
				}
			}
		}

		if reason != nil {
			serverAgentErrs[server.Name] = reason
		}
		if unusable {
			skipRemote[server.Name] = true
			noSigner = append(noSigner, ErrConnect{
				Name:   server.Name,
				User:   server.User,
				Host:   server.Host,
				Port:   server.Port,
				Reason: reason.Error(),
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

		// A bastion's own IdentityFile is loaded as a server's is. Without
		// it, the bastion still connects as the server does.
		for j, bastion := range server.Bastions {
			if bastion.IdentityFile == nil || skipRemote[server.Name] {
				continue
			}
			name := bastionSignerName(server.Name, j)
			signers.agents[name] = signers.bastions[server.Name][j]
			b := dao.Server{Name: name, Host: bastion.Host, User: bastion.User, Port: bastion.Port, IdentityFile: bastion.IdentityFile, PubFile: bastion.PubFile}
			if err := populateSigners(run.Canceler.Context(), b, &signers, run.NoPrompt); err != nil {
				bastionKeyErrs[server.Name] = appendReason(bastionKeyErrs[server.Name], fmt.Errorf("bastion %s: %w", net.JoinHostPort(bastion.Host, fmt.Sprint(bastion.Port)), err))
			}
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
			for j, keys := range signers.bastions[server.Name] {
				bastionAuth = append(bastionAuth, getAuthMethod(server, &signers, keys, bastionKey(server, j, &signers)...))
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
		// Only a refused login may be due to a key sake couldn't use, not a
		// host that is down or a host key that changed
		if strings.Contains(err.Reason, "unable to authenticate") {
			// The agent's keys didn't work, the key that needs a passphrase may have
			if passErr, ok := passphraseErrs[err.Name]; ok {
				err.Reason = fmt.Sprintf("%s; %s", err.Reason, passErr)
			}
			// The server connected without its agent, which may have the key
			if agentErr, ok := serverAgentErrs[err.Name]; ok {
				err.Reason = fmt.Sprintf("%s; %s", err.Reason, agentErr)
			}
			// Or a bastion without its own key
			if keyErr, ok := bastionKeyErrs[err.Name]; ok {
				err.Reason = fmt.Sprintf("%s; %s", err.Reason, keyErr)
			}
		}
		unreachable = append(unreachable, err)
	}

	return unreachable, nil
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// appendReason adds an error to the reason a server is unreachable, so each
// one is shown, not only the first
func appendReason(reason, err error) error {
	if reason == nil {
		return err
	}
	return fmt.Errorf("%w; %w", reason, err)
}

// resolveBastion gives a bastion the settings of its own section in the ssh
// config, found by its host as written, as ssh does for a jump host: the
// HostName, the User and Port unless the bastion sets them itself, and the
// IdentityAgent and IdentityFile. An IdentityFile that doesn't exist is
// skipped, as in ssh.
func resolveBastion(sshConfig *core.SSHConfig, bastion dao.Bastion, explicitUser, explicitPort bool) (dao.Bastion, error) {
	alias := bastion.Host
	// A host without a section of its own, like a bare IP, gets the settings
	// of the wildcard sections that match it, as in ssh
	section := sshConfig.Resolve(alias)
	if section.User != "" && !explicitUser {
		bastion.User = section.User
	}
	if section.Port != "" && !explicitPort {
		p, err := strconv.ParseUint(section.Port, 10, 16)
		if err != nil {
			return bastion, fmt.Errorf("bastion %s: port %q: %w", alias, section.Port, err)
		}
		bastion.Port = uint16(p)
	}
	if section.HostName != "" {
		bastion.Host = hostNameAsWritten(section.HostName, alias)
	}
	bastion.Alias = alias

	// As in ssh, the local user logs in to a bastion with no other user
	if bastion.User == "" {
		if u, err := user.Current(); err == nil {
			bastion.User = u.Username
		}
	}

	bastion.IdentityAgent = sshConfig.IdentityAgentFor(core.SSHTarget{Host: alias, HostName: section.HostName, User: bastion.User})

	// The first IdentityFile that exists, as ssh skips one that doesn't
	for _, identityFile := range section.IdentityFiles {
		file, err := core.ExpandPath(identityFile)
		if err != nil || !fileExists(file) {
			continue
		}
		bastion.IdentityFile = &file
		if pub := file + ".pub"; fileExists(pub) {
			bastion.PubFile = &pub
		}
		break
	}

	return bastion, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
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

	waitProxyCommands()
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
		// The key is matched in the agent with its .pub file, so the
		// server's own .pub file goes with it
		var pubFile *string
		if pub := runFlags.IdentityFile + ".pub"; fileExists(pub) {
			pubFile = &pub
		}
		for i := range *servers {
			(*servers)[i].IdentityFile = &runFlags.IdentityFile
			(*servers)[i].PubFile = pubFile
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
		// The bastions, from the ssh config's ProxyJump, unless sake sets
		// them, each resolved with its own section in the ssh config, as ssh
		// does: an alias gets its HostName, User and Port, unless a hop sets
		// them, and its IdentityAgent and IdentityFile. ProxyJump none is no
		// bastion, as in ssh.
		var bastionErr error
		// A ProxyCommand connects to the server, instead of the ProxyJump of
		// the ssh config, but not if sake sets bastions
		proxyJump := serv.ProxyJump
		if len((*servers)[i].Bastions) == 0 && serv.ProxyCommand != "" {
			(*servers)[i].ProxyCommand = serv.ProxyCommand
			proxyJump = ""
		}
		if proxyJump != "" && !strings.EqualFold(proxyJump, "none") && len((*servers)[i].Bastions) == 0 {
			for _, hop := range strings.Split(proxyJump, ",") {
				// As in ssh, a hop is on port 22 and the local user's unless it
				// or its section sets them, not the server's
				user, host, port, err := core.ParseHostName(hop, "", 22)
				if err != nil {
					bastionErr = err
					break
				}
				userSet, portSet := core.HostSets(hop)
				bastion, err := resolveBastion(sshConfig, dao.Bastion{Host: host, User: user, Port: port}, userSet, portSet)
				if err != nil {
					bastionErr = err
					break
				}
				(*servers)[i].Bastions = append((*servers)[i].Bastions, bastion)
			}
		} else {
			// The bastions sake sets, whose User and Port win if it writes them
			// and the ssh config's section's otherwise, as for a server
			for j, bastion := range (*servers)[i].Bastions {
				if (*servers)[i].Bastions[j], bastionErr = resolveBastion(sshConfig, bastion, bastion.UserSet, bastion.PortSet); bastionErr != nil {
					break
				}
			}
		}
		if bastionErr != nil {
			errConnects = append(errConnects, ErrConnect{
				Name:   (*servers)[i].Name,
				User:   (*servers)[i].User,
				Host:   (*servers)[i].Host,
				Port:   (*servers)[i].Port,
				Reason: bastionErr.Error(),
			})
			continue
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
		if (*servers)[i].HostAlias == "" {
			(*servers)[i].HostAlias = (*servers)[i].Host
		}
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
func serverKeys(server dao.Server, signers *Signers, agent []ssh.Signer, first []ssh.Signer) []ssh.Signer {
	keys := slices.Clone(first)
	if identityKey, found := identityKey(server.Name, server.IdentityFile, signers); found {
		keys = append(keys, identityKey)
	}
	keys = append(keys, agent...)

	// Each key once, where it's first
	var unique []ssh.Signer
	for _, key := range keys {
		if !slices.ContainsFunc(unique, func(k ssh.Signer) bool {
			return bytes.Equal(k.PublicKey().Marshal(), key.PublicKey().Marshal())
		}) {
			unique = append(unique, key)
		}
	}
	return unique
}

// identityKey returns the key of an identity file, from the agent if it has
// it, for the given server or bastion
func identityKey(name string, identityFile *string, signers *Signers) (ssh.Signer, bool) {
	if key, found := signers.agentKeys[name]; found {
		return key, true
	}
	if identityFile != nil {
		key, found := signers.identities[*identityFile]
		return key, found
	}
	return nil, false
}

// bastionSignerName is the name a server's bastion's own key is kept under
func bastionSignerName(server string, bastion int) string {
	return fmt.Sprintf("%s\x00bastion %d", server, bastion)
}

// bastionKey returns the key of a bastion's own IdentityFile, if any, which
// it's offered first
func bastionKey(server dao.Server, j int, signers *Signers) []ssh.Signer {
	if key, found := identityKey(bastionSignerName(server.Name, j), server.Bastions[j].IdentityFile, signers); found {
		return []ssh.Signer{key}
	}
	return nil
}

// getAuthMethod returns how the server, or one of its bastions, with the keys
// of its agent, authenticates
func getAuthMethod(server dao.Server, signers *Signers, agent []ssh.Signer, first ...ssh.Signer) []ssh.AuthMethod {
	var authMethods []ssh.AuthMethod
	publicKeys := serverKeys(server, signers, agent, first)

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

// cmdBecome returns who a command runs as, nil to run it as the user the
// server is connected as. The command's own setting comes before the task's,
// then the server's, then the config's. A command that runs on the machine
// sake runs on, locally or with a tty, never becomes another user, as sudo is
// for the commands run over ssh.
func (run *Run) cmdBecome(cmd *dao.TaskCmd, task *dao.Task, server *dao.Server) *Become {
	if cmd.Local || server.Local || cmd.TTY {
		return nil
	}

	become, user := dao.ResolveBecome(
		dao.BecomeSetting{Become: cmd.Become, User: cmd.BecomeUser},
		dao.BecomeSetting{Become: task.Become, User: task.BecomeUser},
		dao.BecomeSetting{Become: server.Become, User: server.BecomeUser},
		dao.BecomeSetting{Become: run.Config.Become, User: run.Config.BecomeUser},
	)
	if !become {
		return nil
	}

	password, found := run.becomePasswords[server.Name]
	return &Become{User: user, Password: password, Empty: found && password == "", CantAsk: run.becomeCantAsk[server.Name]}
}

// ResolveBecomePasswords finds the password sudo asks for, for each server a
// command of the task becomes another user on: the one asked for with
// --become-ask-pass, else the server's become_password, else the one asked for
// with become_ask_pass, else the become_password of the config. A
// become_password that's a `$(command)` is evaluated, once. The password is
// asked for once, on the terminal, and not at all if no command becomes another
// user, or if every server has a password that isn't asked for.
func (run *Run) ResolveBecomePasswords(runFlags *core.RunFlags) error {
	var needy []dao.Server
	for _, server := range run.Servers {
		for j := range run.Task.Tasks {
			if run.cmdBecome(&run.Task.Tasks[j], run.Task, &server) != nil {
				needy = append(needy, server)
				break
			}
		}
	}
	if len(needy) == 0 {
		return nil
	}

	ctx := context.Background()
	if run.Canceler != nil {
		ctx = run.Canceler.Context()
	}

	cache := run.BecomeCache
	if cache == nil {
		cache = &BecomeCache{}
	}
	if cache.evaluated == nil {
		cache.evaluated = map[string]string{}
	}

	// Evaluated once each, as a command like `pass show` may ask for input too
	evaluate := func(raw string) (string, error) {
		if pw, ok := cache.evaluated[raw]; ok {
			return pw, nil
		}
		pw, err := dao.EvaluatePasswordContext(ctx, raw)
		if err != nil {
			return "", err
		}
		// sudo reads one line, and commands like `pass show` print more
		pw, _, _ = strings.Cut(pw, "\n")
		pw = strings.TrimSuffix(pw, "\r")
		cache.evaluated[raw] = pw
		return pw, nil
	}

	passwords := map[string]string{}
	cantAsk := map[string]bool{}
	ask := func(server string) error {
		if run.NoPrompt {
			cantAsk[server] = true
			return nil
		}
		if cache.asked == nil {
			pw, err := askBecomePassword()
			if err != nil {
				return err
			}
			cache.asked = &pw
		}
		passwords[server] = *cache.asked
		return nil
	}

	for _, server := range needy {
		var err error
		switch {
		case runFlags.BecomeAskPass:
			// Asked for on the command line, so it beats the config
			err = ask(server.Name)
		case server.BecomePassword != nil:
			passwords[server.Name], err = evaluate(*server.BecomePassword)
		case run.Config.BecomeAskPass && (!run.NoPrompt || run.Config.BecomePassword == nil):
			err = ask(server.Name)
		case run.Config.BecomePassword != nil:
			passwords[server.Name], err = evaluate(*run.Config.BecomePassword)
		}
		if err != nil {
			return err
		}
	}

	run.becomePasswords = passwords
	run.becomeCantAsk = cantAsk
	return nil
}

// BecomeCache holds the become passwords that were asked for and evaluated
type BecomeCache struct {
	asked     *string           // nil until asked for
	evaluated map[string]string // by become_password
}

// askBecomePassword asks for the password for sudo on the terminal
func askBecomePassword() (string, error) {
	if !term.IsTerminal(int(syscall.Stdin)) {
		return "", errors.New("become_ask_pass and --become-ask-pass need a terminal to ask for the password on")
	}

	fmt.Fprint(os.Stderr, "BECOME password: ")
	pw, err := term.ReadPassword(int(syscall.Stdin))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}

	return string(pw), nil
}
