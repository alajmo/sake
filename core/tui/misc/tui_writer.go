package misc

import (
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rivo/tview"

	"github.com/alajmo/sake/core"
)

// writerDrawInterval throttles the repaints triggered by streamed output so a
// high-volume run coalesces its writes into at most ~10 redraws per second
// instead of one draw per chunk.
const writerDrawInterval = 100 * time.Millisecond

// ThreadSafeWriter wraps a tview.ANSIWriter to make it thread-safe and, as the
// stream sink the TUI hands to the run engine, repaints the screen (throttled)
// as output arrives. This keeps core a plain io.Writer while output still
// streams live instead of appearing only after the run completes.
type ThreadSafeWriter struct {
	writer io.Writer
	mutex  sync.Mutex
}

// NewThreadSafeWriter creates a new thread-safe writer for tview
func NewThreadSafeWriter(view *tview.TextView) *ThreadSafeWriter {
	return &ThreadSafeWriter{
		writer: tview.ANSIWriter(view),
	}
}

// Write implements io.Writer interface in a thread-safe manner
func (w *ThreadSafeWriter) Write(p []byte) (n int, err error) {
	w.mutex.Lock()
	n, err = w.writer.Write(p)
	w.mutex.Unlock()

	requestDraw()
	return n, err
}

// drawRequests holds a request to repaint, which requestDraw adds and drawer
// takes. Requests made while one is waiting are the same request.
var drawRequests = make(chan struct{}, 1)

var startDrawer sync.Once

// requestDraw asks for a repaint, at most one per writerDrawInterval. One
// goroutine draws, so a draw that blocks (App.Draw waits for the event loop,
// which waits while the TUI is suspended in $EDITOR or ssh) doesn't pile up
// goroutines. A request made while a draw is going on gets its own draw, so
// the last output is shown.
func requestDraw() {
	startDrawer.Do(func() { go drawer(drawRequests, writerDrawInterval, drawApp) })
	request(drawRequests)
}

// request adds a request to requests, unless one is waiting
func request(requests chan struct{}) {
	select {
	case requests <- struct{}{}:
	default:
	}
}

// drawer calls draw for each request, after interval so that the writes of
// an interval share a draw
func drawer(requests <-chan struct{}, interval time.Duration, draw func()) {
	for range requests {
		time.Sleep(interval)
		draw()
	}
}

// drawApp repaints the TUI. App.Draw goes through the event loop, so it's
// safe from any goroutine.
func drawApp() {
	if App != nil {
		App.Draw()
	}
}

// Where EscapeWriter is in an ANSI escape sequence, as in tview's ANSIWriter
const (
	ansiText = iota
	ansiEscape
	ansiControlSequence
	ansiSubstring
)

// What EscapeWriter has seen of a possible tag
const (
	tagNone    = iota
	tagOpen    // A "["
	tagPending // A "[", then other characters, then any number of "["
)

// EscapeWriter writes command output to a writer for a TextView with dynamic
// colors (a ThreadSafeWriter), so that text the view would read as a tag, such
// as "[ok]" or "[red]", is shown as is. ANSI escape sequences pass through, for
// tview's ANSIWriter to turn into tags.
//
// tview shows "[x[]" as "[x]": a "[" before the closing "]" escapes a tag. The
// view reads a "[", one or more characters other than brackets, any number of
// "[" and a "]" as a tag or an escaped tag, across lines too. EscapeWriter adds
// a "[" before each such "]", which the view then drops.
//
// The state is kept across writes, as io.Copy can split a tag, an escape
// sequence or a character, and the writer is safe for concurrent use.
// ANSIWriter decodes each write on its own, so the bytes of a character split
// across writes are held back until the rest arrives.
type EscapeWriter struct {
	writer  io.Writer
	mutex   sync.Mutex
	ansi    int
	tag     int
	buf     []byte
	partial []byte // The start of a character split across writes

	// Leaves out ANSI escape sequences, so the view shows no colors
	noColor bool
}

// NewEscapeWriter returns an EscapeWriter that writes to writer
func NewEscapeWriter(writer io.Writer) *EscapeWriter {
	return &EscapeWriter{writer: writer}
}

// WithoutColors makes w leave out ANSI escape sequences, so that the view
// shows the output without colors, for a task with NO_COLOR
func (w *EscapeWriter) WithoutColors() *EscapeWriter {
	w.noColor = true
	return w
}

// Escape escapes s like EscapeWriter, for text written to the view in one go
func Escape(s string) string {
	var b strings.Builder
	_, _ = NewEscapeWriter(&b).Write([]byte(s))
	return b.String()
}

// EscapeText returns text from the config, such as a name or a command, for
// a view's markup, so that it's shown as is: without ANSI escape sequences,
// which only command output is converted from, and with tag-like text escaped
func EscapeText(s string) string {
	return Escape(core.Strip(s))
}

// ShownText returns the text a view shows for text in its markup
func ShownText(text string) string {
	return tview.NewTextView().SetDynamicColors(true).SetText(text).GetText(true)
}

// Write escapes p and writes it in one write. It returns len(p), as io.Copy
// expects, not the number of bytes written with the escapes.
func (w *EscapeWriter) Write(p []byte) (int, error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	data := p
	if len(w.partial) > 0 {
		data = append(w.partial, p...)
		w.partial = nil
	}

	w.buf = w.buf[:0]
	for i := 0; i < len(data); {
		if !utf8.FullRune(data[i:]) {
			w.partial = append([]byte(nil), data[i:]...)
			break
		}

		// Decode as ANSIWriter does, so both see the same characters
		r, size := utf8.DecodeRune(data[i:])
		if r == ']' && w.ansi == ansiText && w.tag == tagPending {
			w.buf = append(w.buf, '[')
		}
		inEscape := w.ansi != ansiText || r == '\x1b'
		w.step(r)
		if !w.noColor || !inEscape {
			w.buf = append(w.buf, data[i:i+size]...)
		}
		i += size
	}

	if _, err := w.writer.Write(w.buf); err != nil {
		return 0, err
	}
	return len(p), nil
}

// step moves past r, mirroring ANSIWriter's handling of escape sequences
func (w *EscapeWriter) step(r rune) {
	switch w.ansi {
	case ansiEscape:
		switch r {
		case '[':
			w.ansi = ansiControlSequence
		case 'P', ']', 'X', '^', '_':
			w.ansi = ansiSubstring
		case 'c': // Reset, written as a tag
			w.tag = tagNone
			w.ansi = ansiText
		default:
			w.ansi = ansiText
		}
	case ansiControlSequence:
		switch {
		case r >= 0x20 && r <= 0x3f: // Parameter and intermediate bytes
		case r == 'm': // Colors and attributes, written as a tag
			w.tag = tagNone
			w.ansi = ansiText
		case r == 'E': // Next line, written as newlines
			w.text('\n')
			w.ansi = ansiText
		default: // The final byte, or a byte that ends the sequence
			w.ansi = ansiText
		}
	case ansiSubstring:
		if r == '\x1b' {
			w.ansi = ansiEscape
		}
	default:
		if r == '\x1b' {
			w.ansi = ansiEscape
		} else {
			w.text(r)
		}
	}
}

// text moves past r, a character the view shows
func (w *EscapeWriter) text(r rune) {
	switch {
	case r == '[':
		if w.tag == tagNone {
			w.tag = tagOpen
		}
	case r == ']':
		w.tag = tagNone
	case w.tag == tagOpen:
		w.tag = tagPending
	}
}
