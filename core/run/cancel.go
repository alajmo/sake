package run

import (
	"errors"
	"sync"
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
}

// NewCanceler returns a Canceler for a run
func NewCanceler() *Canceler {
	return &Canceler{stops: make(map[int]func())}
}

// Cancel stops what the run started, and keeps it from starting more
func (c *Canceler) Cancel() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.canceled = true
	for id, stop := range c.stops {
		stop()
		delete(c.stops, id)
	}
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
