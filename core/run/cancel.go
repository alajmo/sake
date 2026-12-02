package run

import (
	"context"
	"errors"
	"net"
	"sync"

	"golang.org/x/crypto/ssh"
)

// ErrCanceled is returned for a command or connection that would start after
// its run is canceled
var ErrCanceled = errors.New("the run is canceled")

// Canceler cancels a run from another goroutine: it stops the run's local
// commands that run in their own process group (see Run.OwnProcessGroups),
// with the processes they started, and closes the run's SSH connections.
// Commands and connections that would start after Cancel fail with
// ErrCanceled. A nil Canceler never cancels.
type Canceler struct {
	mu       sync.Mutex
	canceled bool
	stops    map[int]func()
	next     int

	// Done when the run is canceled, for connections being made
	ctx    context.Context
	cancel context.CancelFunc
}

// NewCanceler returns a Canceler for a run
func NewCanceler() *Canceler {
	ctx, cancel := context.WithCancel(context.Background())
	return &Canceler{stops: make(map[int]func()), ctx: ctx, cancel: cancel}
}

// Cancel stops what the run started, and keeps it from starting more. It
// returns at once: the stops run in their own goroutines, as one can block
// (taskkill on Windows, closing a connection through a stalled bastion), and
// Cancel runs on the TUI's event loop.
func (c *Canceler) Cancel() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.canceled = true
	c.cancel()
	stops := c.stops
	c.stops = make(map[int]func())
	c.mu.Unlock()

	for _, stop := range stops {
		go stop()
	}
}

// Context returns a context that Cancel cancels, for the run's $(...)
// evaluations
func (c *Canceler) Context() context.Context {
	if c == nil {
		return context.Background()
	}
	return c.ctx
}

// Canceled reports whether Cancel was called
func (c *Canceler) Canceled() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.canceled
}

// start calls start, and keeps stop for Cancel to call if start succeeds,
// unless the run is canceled. Cancel can't come between the two. It returns
// a function that forgets stop, for when what start started is done.
func (c *Canceler) start(start func() error, stop func()) (forget func(), err error) {
	if c == nil {
		return func() {}, start()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.canceled {
		return nil, ErrCanceled
	}
	if err := start(); err != nil {
		return nil, err
	}

	id := c.next
	c.next++
	c.stops[id] = stop
	return func() {
		c.mu.Lock()
		delete(c.stops, id)
		c.mu.Unlock()
	}, nil
}

// dialSSH returns ssh.Dial, which with a Canceler Cancel aborts, also while it
// connects or sets up the SSH connection
func (c *Canceler) dialSSH() SSHDialFunc {
	if c == nil {
		return ssh.Dial
	}
	return func(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
		dialer := net.Dialer{Timeout: config.Timeout}
		conn, err := dialer.DialContext(c.ctx, network, addr)
		if err != nil {
			return nil, err
		}

		// Cancel closes the connection while the SSH connection is set up
		forget, err := c.start(func() error { return nil }, func() { _ = conn.Close() })
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		defer forget()

		sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		return ssh.NewClient(sshConn, chans, reqs), nil
	}
}
