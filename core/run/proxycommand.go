package run

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/alajmo/sake/core/dao"
)

// expandProxyCommand returns a server's ProxyCommand with the tokens ssh
// expands in it replaced: %h is the host, %n the host as written, %p the port,
// %r the user, %u the local user, %C a hash of them, %% a % and so on. A token
// ssh doesn't have is an error, instead of a command that was never written.
func expandProxyCommand(command string, server dao.Server) (string, error) {
	var b strings.Builder
	for i := 0; i < len(command); i++ {
		if command[i] != '%' {
			b.WriteByte(command[i])
			continue
		}

		i++
		if i == len(command) {
			return "", errors.New("ProxyCommand ends with a lone %")
		}
		switch command[i] {
		case 'n':
			b.WriteString(cmp.Or(server.HostAlias, server.Host))
		case 'k':
			b.WriteString(server.Host)
		case 'j':
			// The ProxyJump, which a ProxyCommand excludes
		case 'T':
			b.WriteString("NONE")
		default:
			// %%, %h, %p, %r, %u, %d, %i, %l, %L and %C, as in IdentityAgent
			value, err := agentToken(command[i], server)
			if err != nil {
				return "", fmt.Errorf("ProxyCommand: %w", err)
			}
			b.WriteString(value)
		}
	}
	return b.String(), nil
}

// tail keeps the end of what's written to it
type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailSize = 2048

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailSize {
		t.buf = t.buf[len(t.buf)-tailSize:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// stopping holds what waits for the commands being stopped
var stopping struct {
	mu    sync.Mutex
	waits []func()
}

// waitProxyCommands waits for the commands that Close is stopping, up to
// their grace period, so one that ignores SIGTERM is killed before sake
// exits, not left running
func waitProxyCommands() {
	stopping.mu.Lock()
	waits := stopping.waits
	stopping.waits = nil
	stopping.mu.Unlock()
	for _, wait := range waits {
		wait()
	}
}

// proxyAddr is the address of a connection made by a command
type proxyAddr string

func (proxyAddr) Network() string  { return "proxycommand" }
func (a proxyAddr) String() string { return string(a) }

// proxyConn is a connection over the input and output of a command, as ssh
// connects through a ProxyCommand. It has no deadlines, like a connection
// through a bastion.
type proxyConn struct {
	addr   string
	cmd    *exec.Cmd
	in     *os.File // the command's stdin
	out    *os.File // the command's stdout
	stderr *tail

	reaped  chan struct{} // closed when the command has ended
	waitErr error         // why, set before reaped is closed
	// Whether the command ended by itself, before Close stopped it: its output
	// ended or its input is closed
	endedBySelf atomic.Bool

	closeOnce sync.Once
}

// startProxyCommand starts the command, which connects to addr
func startProxyCommand(command, addr string) (*proxyConn, error) {
	// Pipes made here, not by exec, so the command's output is still there to
	// read after it ends, which exec's pipes don't promise
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, err
	}

	conn := &proxyConn{addr: addr, in: stdinW, out: stdoutR, stderr: &tail{}, reaped: make(chan struct{})}
	conn.cmd = proxyShell(command)
	// Wait gives up on the pipes of a process that outlives its group, like
	// one that started another session, instead of never returning
	conn.cmd.WaitDelay = 2 * time.Second
	conn.cmd.Stdin = stdinR
	conn.cmd.Stdout = stdoutW
	conn.cmd.Stderr = conn.stderr
	setOwnProcessGroup(conn.cmd)

	err = conn.cmd.Start()
	// The command has its ends, these are for it
	_ = stdinR.Close()
	_ = stdoutW.Close()
	if err != nil {
		_ = stdinW.Close()
		_ = stdoutR.Close()
		return nil, fmt.Errorf("ProxyCommand: %w", err)
	}

	go func() {
		conn.waitErr = conn.cmd.Wait()
		close(conn.reaped)
	}()
	return conn, nil
}

func (c *proxyConn) Read(p []byte) (int, error) {
	n, err := c.out.Read(p)
	if err == io.EOF {
		c.endedBySelf.Store(true)
	}
	return n, err
}

func (c *proxyConn) Write(p []byte) (int, error) {
	n, err := c.in.Write(p)
	// A command that ended before the write has a broken pipe, which comes
	// before a read sees its output end. After Close the file is closed.
	if err != nil && !errors.Is(err, os.ErrClosed) {
		c.endedBySelf.Store(true)
	}
	return n, err
}

// Close ends the command and the processes it started. It doesn't wait for
// them, as it's also what aborts a connection that stalled.
func (c *proxyConn) Close() error {
	c.closeOnce.Do(func() {
		_ = c.in.Close()
		_ = c.out.Close()
		wait := stopProcessGroup(c.cmd, c.reaped)
		stopping.mu.Lock()
		stopping.waits = append(stopping.waits, wait)
		stopping.mu.Unlock()
	})
	return nil
}

func (c *proxyConn) LocalAddr() net.Addr                { return proxyAddr("proxycommand") }
func (c *proxyConn) RemoteAddr() net.Addr               { return proxyAddr(c.addr) }
func (c *proxyConn) SetDeadline(_ time.Time) error      { return nil }
func (c *proxyConn) SetReadDeadline(_ time.Time) error  { return nil }
func (c *proxyConn) SetWriteDeadline(_ time.Time) error { return nil }

// explain adds to err what the command said and how it ended, which is the
// reason the connection failed more often than the SSH handshake's
func (c *proxyConn) explain(err error) error {
	select {
	case <-c.reaped:
	case <-time.After(time.Second):
	}

	reason := err.Error()
	var exitErr *exec.ExitError
	select {
	case <-c.reaped:
		// Only a command that ended by itself failed: one that was stopped may
		// have exited with a status for it
		if c.endedBySelf.Load() && errors.As(c.waitErr, &exitErr) && exitErr.ExitCode() > 0 {
			reason += fmt.Sprintf("; ProxyCommand exited with status %d", exitErr.ExitCode())
		}
	default:
	}
	if stderr := c.stderr.String(); stderr != "" {
		reason += "; ProxyCommand: " + stderr
	}
	return errors.New(reason)
}

// dialProxyCommand returns the dialer of a server with a ProxyCommand, which
// sets up the SSH connection over the command, as it does over TCP, with
// Cancel ending it
func (c *Canceler) dialProxyCommand(server dao.Server) SSHDialFunc {
	return func(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
		command, err := expandProxyCommand(server.ProxyCommand, server)
		if err != nil {
			return nil, err
		}
		conn, err := startProxyCommand(command, addr)
		if err != nil {
			return nil, err
		}

		if c != nil {
			// Cancel ends the command while the SSH connection is set up
			forget, err := c.start(func() error { return nil }, func() { _ = conn.Close() })
			if err != nil {
				_ = conn.Close()
				return nil, err
			}
			defer forget()
		}

		client, err := newClientConn(conn, addr, config, func() { _ = conn.Close() })
		if err != nil {
			return nil, conn.explain(err)
		}
		return client, nil
	}
}

var _ io.ReadWriteCloser = (*proxyConn)(nil)
