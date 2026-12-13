package run

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kevinburke/ssh_config"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/term"

	"github.com/alajmo/sake/core/dao"
)

var ResetColor = "\033[0m"

// Client is a wrapper over the SSH connection/sessions.
type SSHClient struct {
	conn *ssh.Client

	Name         string
	User         string
	Host         string
	Port         uint16
	IdentityFile string
	Password     string
	AuthMethod   []ssh.AuthMethod

	// NoPrompt fails the connection to a host whose key isn't in the known
	// hosts file, instead of asking whether to trust it
	NoPrompt bool

	connString string
	connOpened bool

	// The bastions the connection goes through, closed with it
	bastions []*SSHClient
	// Closes the TCP connection under the connection, for one through bastions
	closeTransport func()

	Sessions []SSHSession
}

type SSHSession struct {
	sess         *ssh.Session
	remoteStdout io.Reader
	remoteStderr io.Reader
	sessOpened   bool
	running      bool
}

type Identity struct {
	IdentityFile *string
	Password     *string
}

// SSHDialFunc can dial an ssh server and return a client
type SSHDialFunc func(net, addr string, config *ssh.ClientConfig) (*ssh.Client, error)

// Connect creates SSH connection to a specified host.
func (c *SSHClient) Connect(
	dialer SSHDialFunc,
	disableVerifyHost bool,
	knownHostsFile string,
	defaultTimeout uint,
	mu *sync.Mutex,
) *ErrConnect {
	return c.ConnectWith(dialer, disableVerifyHost, knownHostsFile, defaultTimeout, mu)
}

// ConnectWith creates a SSH connection to a specified host. It will use dialer to establish the
// connection.
func (c *SSHClient) ConnectWith(
	dialer SSHDialFunc,
	disableVerifyHost bool,
	knownHostsFile string,
	defaultTimeout uint,
	mu *sync.Mutex,
) *ErrConnect {
	if c.connOpened {
		return &ErrConnect{
			Name:   c.Name,
			User:   c.User,
			Host:   c.Host,
			Port:   c.Port,
			Reason: "Already connected",
		}
	}

	c.connString = net.JoinHostPort(c.Host, fmt.Sprint(c.Port))

	config := &ssh.ClientConfig{
		User: c.User,
		Auth: c.AuthMethod,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			if !disableVerifyHost {
				return VerifyHost(knownHostsFile, mu, c.NoPrompt, hostname, remote, key)
			}
			return nil
		},
		Timeout: time.Duration(defaultTimeout) * time.Second,
	}

	var err error
	c.conn, err = dialer("tcp", c.connString, config)
	if err != nil {
		return &ErrConnect{
			Name:   c.Name,
			User:   c.User,
			Host:   c.Host,
			Port:   c.Port,
			Reason: err.Error(),
		}
	}
	c.connOpened = true

	return nil
}

// Run runs a command remotely on c.host.
func (c *SSHClient) Run(i int, cmd Cmd) error {
	// TODO: What to do about these?
	// if c.Sessions[i].running {
	// 	return fmt.Errorf("Session already running")
	// }
	// if c.Sessions[i].sessOpened {
	// 	return fmt.Errorf("Session already connected")
	// }

	sess, err := c.conn.NewSession()
	if err != nil {
		return err
	}

	// Nothing writes to the command's stdin, so it gets EOF (sess.Stdin is
	// nil) instead of waiting for input that never comes. Except when the
	// command becomes another user: sudo reads the password from it, and the
	// script sudo runs reads the env.
	var stdin io.WriteCloser
	become := cmd.Become
	if become != nil {
		b := *become
		b.Prompt, err = newBecomePrompt()
		if err != nil {
			_ = sess.Close()
			return err
		}
		become = &b

		stdin, err = sess.StdinPipe()
		if err != nil {
			_ = sess.Close()
			return err
		}
	}

	// Wait and Close only see the session once it started, so close it here
	// if it doesn't, or its channel stays open on the connection
	c.Sessions[i].remoteStdout, err = sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return err
	}

	stderr, err := sess.StderrPipe()
	if err != nil {
		_ = sess.Close()
		return err
	}
	var answers *becomeStdin
	if become != nil {
		answers = newBecomeStdin(stdin, become, becomeEnv(cmd.Env))
		c.Sessions[i].remoteStderr = newPromptReader(stderr, become.Prompt, answers.handler())
	} else {
		c.Sessions[i].remoteStderr = stderr
	}

	// Start the remote command.
	if err := sess.Start(remoteCmdString(cmd.Env, cmd.WorkDir, cmd.Shell, cmd.Cmd, become)); err != nil {
		_ = sess.Close()
		return err
	}
	if answers != nil {
		answers.arm()
	}

	c.Sessions[i].sess = sess
	c.Sessions[i].sessOpened = true
	c.Sessions[i].running = true

	return nil
}

// Wait waits until the remote command finishes and exits.
// It closes the SSH session.
func (c *SSHClient) Wait(i int) error {
	if !c.Sessions[i].running {
		return fmt.Errorf("trying to wait on stopped session")
	}

	err := c.Sessions[i].sess.Wait()
	_ = c.Sessions[i].sess.Close()
	c.Sessions[i].running = false
	c.Sessions[i].sessOpened = false

	return err
}

// Close closes the underlying SSH connection and session.
func (c *SSHClient) Close(i int) error {
	if c.Sessions[i].sessOpened {
		_ = c.Sessions[i].sess.Close()
		c.Sessions[i].sessOpened = false
	}
	if !c.connOpened {
		return fmt.Errorf("trying to close the already closed connection")
	}

	err := c.conn.Close()
	for j := len(c.bastions) - 1; j >= 0; j-- {
		_ = c.bastions[j].conn.Close()
	}
	c.connOpened = false
	c.Sessions[i].running = false

	return err
}

func (c *SSHClient) Stderr(i int) io.Reader {
	return c.Sessions[i].remoteStderr
}

func (c *SSHClient) Stdout(i int) io.Reader {
	return c.Sessions[i].remoteStdout
}

// DialThrough will create a new connection from the ssh server c is connected to. DialThrough is an SSHDialer.
func (c *SSHClient) DialThrough(net, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
	conn, err := c.conn.Dial(net, addr)
	if err != nil {
		return nil, err
	}
	// Closing a connection through a bastion sends a message through it, which
	// blocks if the bastion stalled, so a timeout closes the TCP connection the
	// bastions go through instead
	return newClientConn(conn, addr, config, c.transportCloser())
}

// transportCloser returns a func that closes the TCP connection under c's,
// which for a client connected through bastions is the first bastion's. It
// doesn't block, unlike closing a connection through a bastion.
func (c *SSHClient) transportCloser() func() {
	if c.closeTransport != nil {
		return c.closeTransport
	}
	return func() { _ = c.conn.Close() }
}

// dialSSH connects to addr like ssh.Dial, with config.Timeout also limiting
// the SSH handshake
func dialSSH(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
	conn, err := dialHost(context.Background(), &net.Dialer{Timeout: config.Timeout}, network, addr)
	if err != nil {
		return nil, err
	}
	return newClientConn(conn, addr, config, func() { _ = conn.Close() })
}

// newClientConn sets up an SSH connection over conn. config.Timeout, which
// ssh.Dial only uses to connect, also limits the handshake, so a server that
// accepts the connection and never answers is unreachable instead of hanging
// the run. The time spent checking the host key doesn't count, as that can
// ask the user. conn is closed if it fails. abort, which must not block, ends
// conn when the timeout passes.
func newClientConn(conn net.Conn, addr string, config *ssh.ClientConfig, abort func()) (*ssh.Client, error) {
	if config.Timeout <= 0 {
		sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		return ssh.NewClient(sshConn, chans, reqs), nil
	}

	// A connection through a bastion has no deadlines, so a timer closes it
	// instead. The timer pauses while the host key is checked, keeping the time
	// left. done marks the handshake over, fired that the timer closed conn, and
	// gen invalidates a timer callback that already started when the timer is
	// paused.
	var mu sync.Mutex
	var done, fired bool
	var gen int
	var timer *time.Timer
	var armed time.Time
	remaining := config.Timeout
	timedOut := fmt.Errorf("ssh: handshake with %s timed out after %s", addr, config.Timeout)

	// arm starts the timer for the time left; mu is held
	arm := func() {
		gen++
		g := gen
		armed = time.Now()
		timer = time.AfterFunc(remaining, func() {
			mu.Lock()
			fire := !done && g == gen
			if fire {
				fired = true
			}
			mu.Unlock()
			if fire {
				abort()
			}
		})
	}
	mu.Lock()
	arm()
	mu.Unlock()

	// The host key is checked again on each re-key of the connection, after
	// the handshake, when the timer is done with
	cfg := *config
	if config.HostKeyCallback != nil {
		cfg.HostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			mu.Lock()
			if done {
				mu.Unlock()
				return config.HostKeyCallback(hostname, remote, key)
			}
			if fired {
				mu.Unlock()
				return timedOut
			}
			timer.Stop()
			gen++
			remaining -= time.Since(armed)
			if remaining <= 0 {
				fired = true
				mu.Unlock()
				abort()
				return timedOut
			}
			mu.Unlock()

			err := config.HostKeyCallback(hostname, remote, key)

			mu.Lock()
			if !done && !fired {
				arm()
			}
			mu.Unlock()
			return err
		}
	}

	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, &cfg)

	mu.Lock()
	done = true
	timer.Stop()
	closed := fired
	mu.Unlock()

	if closed {
		if err == nil {
			_ = sshConn.Close()
		}
		return nil, timedOut
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return ssh.NewClient(sshConn, chans, reqs), nil
}

func (c *SSHClient) Prefix() (string, string, string, uint16) {
	return c.Name, c.Host, c.User, c.Port
}

func (c *SSHClient) Signal(i int, sig os.Signal) error {
	if !c.Sessions[i].sessOpened {
		return fmt.Errorf("session is not open")
	}

	switch sig {
	case os.Interrupt:
		return c.Sessions[i].sess.Signal(ssh.SIGINT)
	default:
		return fmt.Errorf("%v not supported", sig)
	}
}

func (c *SSHClient) GetName() string {
	return c.Name
}

// VerifyHost validates that the host is found in known_hosts file. An unknown
// host is added if the user trusts it, or fails with noPrompt.
func VerifyHost(knownHostsFile string, mu *sync.Mutex, noPrompt bool, host string, remote net.Addr, key ssh.PublicKey) error {
	// Return error if host not found or known host but key has changed
	hostFound, err := CheckKnownHost(host, remote, key, knownHostsFile)

	// Host in known hosts but key mismatch (possible man in the middle attack)
	if hostFound && err != nil {
		return err
	}

	// Host verified
	if hostFound && err == nil {
		return nil
	}

	if noPrompt {
		return fmt.Errorf("unknown host, its key %s isn't in %s, run a task on it with `sake run` to trust it", ssh.FingerprintSHA256(key), knownHostsFile)
	}

	// Host not found, ask user to check if he trust the host public key
	if !askIsHostTrusted(host, key, mu) {
		return errors.New("you typed no, aborted")
	}

	// Add the new host to known hosts file
	return AddKnownHost(host, key, knownHostsFile)
}

func CheckKnownHost(host string, remote net.Addr, key ssh.PublicKey, knownFile string) (found bool, err error) {
	var keyErr *knownhosts.KeyError

	// Get host key hostKeyCallback
	hostKeyCallback, err := knownhosts.New(knownFile)

	if err != nil {
		// TODO: if known_hosts malformed, return error to user
		// Need to check type of error, for instance: illegal base64 data at input byte 0
		return false, err
	}

	// TODO: For some reason hashed ip6 with port 22 does not work, all other combinations work
	err = hostKeyCallback(host, remote, key)

	// Known host already exists
	if err == nil {
		return true, nil
	}

	// If length of keyErr.Want is greater than 0, this means host has different key
	if errors.As(err, &keyErr) && len(keyErr.Want) > 0 {
		return true, keyErr
	}

	// Key not found in file and is therefor not trusted
	return false, nil
}

func askIsHostTrusted(host string, key ssh.PublicKey, mu *sync.Mutex) bool {
	mu.Lock()
	defer mu.Unlock()

	reader := bufio.NewReader(os.Stdin)

	fmt.Printf("Unknown Host: %s \nFingerprint: %s \n", host, ssh.FingerprintSHA256(key))
	fmt.Print("Would you like to add it? type (y)es or (n)o: ")

	a, err := reader.ReadString('\n')
	if err != nil {
		return false
	}

	return strings.ToLower(strings.TrimSpace(a)) == "yes" || strings.ToLower(strings.TrimSpace(a)) == "y"
}

func AddKnownHost(host string, key ssh.PublicKey, knownFile string) (err error) {
	f, err := os.OpenFile(knownFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}

	defer func() { _ = f.Close() }()

	line := Line(host, key)
	_, err = f.WriteString(line + "\n")

	return err
}

// TODO: Replace this method with known_hosts Line method when issue with ip6 formats is fixed.
// Supported Host formats:
//
//	172.24.2.3
//	172.24.2.3:333 # custom port
//	2001:3984:3989::10
//	[2001:3984:3989::10]:333 # custom port
func Line(address string, key ssh.PublicKey) string {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host = address
		port = "22"
	}

	if port != "22" {
		if strings.Contains(host, ":") {
			// ip6
			host = "[" + host + "]" + ":" + port
		} else {
			// ip4
			host = host + ":" + port
		}
	}

	var entry string
	hash := ssh_config.Get(host, "HashKnownHosts")
	if hash == "yes" {
		entry = knownhosts.HashHostname(host)
	} else {
		entry = host
	}

	return entry + " " + serialize(key)
}

func serialize(k ssh.PublicKey) string {
	return k.Type() + " " + base64.StdEncoding.EncodeToString(k.Marshal())
}

// Process all ENVs into a string of form
// Example output:
// export FOO='bar'; export BAR='baz';
func AsExport(env []string) string {
	exports := ``

	for _, v := range env {
		kv := strings.SplitN(v, "=", 2)
		if len(kv) != 2 {
			continue
		}
		exports += `export ` + kv[0] + `=` + shellQuote(kv[1]) + `;`
	}

	return exports
}

// remoteCmdString builds the command line run by the remote login shell:
// changes to workDir (exiting if that fails, so the command never runs in the
// wrong directory), exports env and runs cmd, passed to shell if one is set. If
// become is set, all of it runs as that user with sudo, and env is left out, as
// it's sent on stdin, see becomeCmdString.
// The cd comes first so task env (e.g. HOME or CDPATH) can't change where it
// goes, and CDPATH is cleared so a relative dir isn't looked up elsewhere.
func remoteCmdString(env []string, workDir string, shell string, cmd string, become *Become) string {
	cd := ""
	if workDir != "" {
		cd = "CDPATH= cd -- " + quoteRemoteDir(workDir) + " || exit 1;"
	}

	if shell != "" {
		cmd = shell + " " + shellQuote(cmd)
	}

	if become != nil {
		return becomeCmdString(cd, cmd, become)
	}

	if prefix := cd + AsExport(env); prefix != "" {
		cmd = prefix + " " + cmd
	}

	return cmd
}

// becomeCmdString returns the command line that runs cmd as become.User, with
// sudo. sudo runs a script with sh, so it all runs as that user, from the
// directory of cd (a `~` in it is that user's home).
//
// sudo logs its command line, so the env of the task, which can hold secrets,
// isn't on it. The script writes a marker to stderr, then reads the exports
// from stdin after a delimiter line, see becomeEnv, and doesn't run cmd without
// all of them.
//
// If sudo needs a password, it asks for it on its stdin (-S), with
// become.Prompt written to stderr (-p) for the client to see, so it never goes
// on a command line. The script points the stdin of cmd at /dev/null. -H sets
// HOME to the user's home, and the -- ends sudo's options so a user name can't
// be one.
func becomeCmdString(cd string, cmd string, become *Become) string {
	script := "printf %s " + shellQuote(becomeStartMarker(become.Prompt)) + " >&2; " +
		`while IFS= read -r __sake_line; do [ "$__sake_line" = ` + becomeEnvDelimiter + ` ] && break; done; ` +
		"__sake_env=$(cat); "
	if cd != "" {
		script += cd + " "
	}
	script += `eval "$__sake_env"; ` +
		`[ "${__sake_env_ok-}" = 1 ] || { echo 'sake: the env of the command did not arrive' >&2; exit 1; }; ` +
		`unset __sake_line __sake_env __sake_env_ok; exec </dev/null; ` + cmd

	return "sudo -S -p " + shellQuote(become.Prompt) + " -u " + shellQuote(become.User) + " -H -- sh -c " + shellQuote(script)
}

// quoteRemoteDir quotes dir for the remote shell, leaving a leading `~`
// unquoted so it expands to the remote user's home directory.
func quoteRemoteDir(dir string) string {
	if dir == "~" {
		return dir
	}

	if rest, found := strings.CutPrefix(dir, "~/"); found {
		return "~/" + shellQuote(rest)
	}

	return shellQuote(dir)
}

// shellQuote wraps a value in single quotes for safe use in a POSIX shell,
// escaping each embedded single quote as a quote, a backslash, a quote and a
// quote.
func shellQuote(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `'\''`) + `'`
}

// jumpHosts returns the bastions as ssh's -J takes them. A bastion is given
// by its alias, not its HostName, so ssh applies the bastion's own ssh config
// section, like its IdentityFile and IdentityAgent.
func jumpHosts(bastions []dao.Bastion) string {
	jumpHosts := []string{}
	for _, bastion := range bastions {
		jumpHosts = append(jumpHosts, fmt.Sprintf("%s@%s:%d", bastion.User, cmp.Or(bastion.Alias, bastion.Host), bastion.Port))
	}
	return strings.Join(jumpHosts, ",")
}

// agentSocket returns the socket of the ssh-agent for server's IdentityAgent
// from the ssh config, read as ssh does, or "" for no agent. Without an
// IdentityAgent it's SSH_AUTH_SOCK.
//
//   - none: no agent
//   - SSH_AUTH_SOCK: SSH_AUTH_SOCK
//   - $VAR: the environment variable VAR, no agent if it's unset
//   - otherwise a path, where ~ is the home directory, ${VAR} the environment
//     variable VAR, and %d, %u, %i, %L, %l, %h, %r, %p and %% the tokens of
//     ssh_config(5)
func agentSocket(server dao.Server) (string, error) {
	identityAgent := server.IdentityAgent
	switch {
	case identityAgent == "" || identityAgent == "SSH_AUTH_SOCK":
		return os.Getenv("SSH_AUTH_SOCK"), nil
	case identityAgent == "none":
		return "", nil
	case strings.HasPrefix(identityAgent, "$") && !strings.HasPrefix(identityAgent, "${"):
		name := identityAgent[1:]
		if !envName.MatchString(name) {
			return "", fmt.Errorf("IdentityAgent %s: invalid environment variable name %q", identityAgent, name)
		}
		return os.Getenv(name), nil
	}

	path, err := expandAgentPath(identityAgent, server)
	if err != nil {
		return "", fmt.Errorf("IdentityAgent %s: %w", identityAgent, err)
	}
	return path, nil
}

// envName is a valid environment variable name
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// expandAgentPath expands ~, ${VAR} and the % tokens in an IdentityAgent path
func expandAgentPath(identityAgent string, server dao.Server) (string, error) {
	path := identityAgent
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = home + strings.TrimPrefix(path, "~")
	}

	var b strings.Builder
	for i := 0; i < len(path); i++ {
		switch {
		case path[i] == '%' && i+1 < len(path):
			i++
			value, err := agentToken(path[i], server)
			if err != nil {
				return "", err
			}
			b.WriteString(value)
		case path[i] == '%':
			return "", errors.New("a % at the end")
		case strings.HasPrefix(path[i:], "${"):
			end := strings.IndexByte(path[i:], '}')
			if end < 0 {
				return "", errors.New("a ${ without }")
			}
			name := path[i+2 : i+end]
			value, found := os.LookupEnv(name)
			if !found {
				return "", fmt.Errorf("%s is not set", name)
			}
			b.WriteString(value)
			i += end
		default:
			b.WriteByte(path[i])
		}
	}
	return b.String(), nil
}

// agentToken returns the value of the % token c in an IdentityAgent path
func agentToken(c byte, server dao.Server) (string, error) {
	switch c {
	case '%':
		return "%", nil
	case 'd':
		return os.UserHomeDir()
	case 'u':
		u, err := user.Current()
		if err != nil {
			return "", err
		}
		return u.Username, nil
	case 'i':
		return strconv.Itoa(os.Getuid()), nil
	case 'l', 'L':
		host, err := os.Hostname()
		if err != nil {
			return "", err
		}
		if c == 'L' {
			host, _, _ = strings.Cut(host, ".")
		}
		return host, nil
	case 'h':
		return server.Host, nil
	case 'r':
		return server.User, nil
	case 'p':
		return strconv.Itoa(int(server.Port)), nil
	case 'C':
		// The hash of the local host name, the host, the port and the user
		local, err := os.Hostname()
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%x", sha1.Sum([]byte(local+server.Host+strconv.Itoa(int(server.Port))+server.User))), nil
	}
	return "", fmt.Errorf("the token %%%c isn't supported", c)
}

// getAgentSigners returns the keys of the ssh-agent at sockPath, and a func
// that closes the connection to it. The signers sign through that connection,
// so close it once the SSH connections are made. Connecting and listing the
// keys take at most timeout, if it's set, so an agent that never answers
// doesn't hang the run.
func getAgentSigners(sockPath string, timeout time.Duration) ([]ssh.Signer, func(), error) {
	sock, err := net.DialTimeout("unix", sockPath, timeout)
	if err != nil {
		return []ssh.Signer{}, func() {}, err
	}
	closeSock := func() { _ = sock.Close() }

	if timeout > 0 {
		if err := sock.SetDeadline(time.Now().Add(timeout)); err != nil {
			closeSock()
			return nil, func() {}, err
		}
	}
	s, err := agent.NewClient(sock).Signers()
	if err != nil {
		closeSock()
		return nil, func() {}, err
	}
	// The keys sign through the connection when connecting to the servers,
	// which has its own timeout
	if err := sock.SetDeadline(time.Time{}); err != nil {
		closeSock()
		return nil, func() {}, err
	}
	return s, closeSock, nil
}

func GetPasswordAuth(ctx context.Context, server dao.Server) (ssh.AuthMethod, error) {
	password, err := dao.EvaluatePasswordContext(ctx, *server.Password)
	if err != nil {
		return nil, err
	}

	return ssh.Password(password), nil
}

// Password protected key
func GetPasswordIdentitySigner(ctx context.Context, server dao.Server) (ssh.Signer, error) {
	var signer ssh.Signer

	data, err := os.ReadFile(*server.IdentityFile)
	if err != nil {
		return nil, err
	}

	var pass *string
	pw, err := dao.EvaluatePasswordContext(ctx, *server.Password)
	pass = &pw
	if err != nil {
		return nil, err
	}

	signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(*pass))
	if err != nil {
		return nil, err
	}

	return signer, nil
}

func GetFingerprintPubKey(server dao.Server) (string, error) {
	data, err := os.ReadFile(*server.PubFile)
	if err != nil {
		return "", err
	}

	pk, _, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return "", err
	}

	return ssh.FingerprintSHA256(pk), nil
}

// PassphraseError is returned for an identity file that needs a passphrase,
// when sake can't ask for it
type PassphraseError struct {
	IdentityFile string
}

func (e *PassphraseError) Error() string {
	return fmt.Sprintf("identity file %s needs a passphrase, add the key to ssh-agent, or run the task with `sake run`", e.IdentityFile)
}

// GetSigner reads the key in identityFile, and asks for its passphrase if it
// needs one, or returns a PassphraseError with noPrompt
func GetSigner(identityFile string, noPrompt bool) (ssh.Signer, error) {
	var signer ssh.Signer
	data, err := os.ReadFile(identityFile)
	if err != nil {
		return nil, err
	}

	signer, err = ssh.ParsePrivateKey(data)
	if err != nil {
		switch e := err.(type) {
		case *ssh.PassphraseMissingError:
			if noPrompt {
				return nil, &PassphraseError{IdentityFile: identityFile}
			}

			// TODO: Let user enter password 3 times, then fail
			fmt.Printf("Enter passphrase for %s: ", identityFile)
			pass, err := term.ReadPassword(int(syscall.Stdin))
			fmt.Println()
			if err != nil {
				return nil, err
			}

			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, pass)
			if err != nil {
				return nil, err
			}
		default:
			return nil, e
		}
	}

	return signer, nil
}

func (c *SSHClient) Connected() bool {
	return c.connOpened
}
