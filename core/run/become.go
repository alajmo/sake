package run

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
)

// becomeStartTimeout is how long sudo may take to start the script of a
// command, from the start and from when the password is sent, before stdin is
// closed
var becomeStartTimeout = time.Minute

// newBecomePrompt returns the prompt for sudo to write to stderr when it asks
// for a password. It's random, so the output of a command can't be taken for
// it, and the client answers only sudo.
func newBecomePrompt() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "[sake-become-" + hex.EncodeToString(b) + "]", nil
}

// becomeStartMarker returns what the script run by sudo writes to stderr when
// it starts, for the client to send it the env and to stop looking for prompts
func becomeStartMarker(prompt string) string {
	return strings.TrimSuffix(prompt, "]") + "-start]"
}

// becomeEnvDelimiter is the line that precedes the env on stdin. The script
// skips what's before it, like the rest of what was sent for sudo to read, so
// that's never evaluated.
const becomeEnvDelimiter = "sake-env"

var envNameRegex = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// becomeEnv returns what the script run by sudo reads from stdin: the
// delimiter, then what it evaluates, which is the exports of env and a last
// line that shows it all arrived. A name that
// sh can't export is skipped with a warning, as sh may give up on the command
// otherwise.
func becomeEnv(env []string) string {
	var valid []string
	warnings := ""
	for _, v := range env {
		name, _, found := strings.Cut(v, "=")
		if !found {
			continue
		}
		if !envNameRegex.MatchString(name) {
			warnings += "printf '%s\\n' " + shellQuote("sake: skipping env "+name+", not a valid name") + " >&2;"
			continue
		}
		valid = append(valid, v)
	}
	return "\n" + becomeEnvDelimiter + "\n" + AsExport(valid) + warnings + "__sake_env_ok=1"
}

// sudo-rs writes a custom prompt as "[sudo: <prompt>] Password: ", followed by
// a newline, where sudo writes just the prompt
const (
	sudoRSPrefix = "[sudo: "
	sudoRSSuffix = "] Password: "
)

// promptHandler is called for what promptReader finds, and returns what to show
// in its place
type promptHandler struct {
	prompt func(n int) string // the n'th prompt of sudo
	start  func() string      // the script of the command started
	end    func() string      // stderr ended [optional]
}

// promptReader reads the stderr of a command run with sudo -S. Until the script
// of the command starts, it removes the prompts of sudo from what it returns,
// with the text sudo-rs puts around them, and the start marker of the script.
// After that, it returns what it reads as it is.
type promptReader struct {
	r       io.Reader
	prompt  []byte
	wrapped []byte // the prompt as sudo-rs writes it
	start   []byte
	handler promptHandler
	started bool

	buf    []byte
	held   []byte // read, but could be the start of a prompt
	out    []byte // to return
	err    error
	count  int
	dropNL bool // the next byte is the newline sudo-rs writes after its prompt
}

func newPromptReader(r io.Reader, prompt string, handler promptHandler) *promptReader {
	return &promptReader{
		r:       r,
		prompt:  []byte(prompt),
		wrapped: []byte(sudoRSPrefix + prompt + sudoRSSuffix),
		start:   []byte(becomeStartMarker(prompt)),
		handler: handler,
		buf:     make([]byte, 4096),
	}
}

func (p *promptReader) Read(b []byte) (int, error) {
	for len(p.out) == 0 {
		if p.err != nil {
			return 0, p.err
		}

		n, err := p.r.Read(p.buf)
		p.err = err
		p.held = append(p.held, p.buf[:n]...)
		if !p.started {
			p.scan()
		}
		if p.started {
			p.out = append(p.out, p.held...)
			p.held = nil
		}
		if p.err != nil && p.handler.end != nil {
			p.out = append(p.out, p.handler.end()...)
			p.handler.end = nil
		}
	}

	n := copy(b, p.out)
	p.out = p.out[n:]
	return n, nil
}

// scan moves what's held to what's returned, up to the start marker, answering
// the prompts. It keeps the end that could be the start of a prompt or of the
// marker, if the rest of it comes in the next read.
func (p *promptReader) scan() {
	p.dropLeadingNL()

	keep := 0
	for {
		i := bytes.Index(p.held, p.prompt)
		if s := bytes.Index(p.held, p.start); s >= 0 && (i < 0 || s < i) {
			p.out = append(p.out, p.held[:s]...)
			p.held = p.held[s+len(p.start):]
			p.started = true
			p.out = append(p.out, p.handler.start()...)
			return
		}
		if i < 0 {
			break
		}
		start, end := i, i+len(p.prompt)
		wrapped := false
		if bytes.HasSuffix(p.held[:i], []byte(sudoRSPrefix)) {
			rest := p.held[end:]
			if bytes.HasPrefix(rest, []byte(sudoRSSuffix)) {
				start -= len(sudoRSPrefix)
				end += len(sudoRSSuffix)
				wrapped = true
			} else if p.err == nil && bytes.HasPrefix([]byte(sudoRSSuffix), rest) {
				// The rest of it comes in the next read
				keep = len(p.held) - (i - len(sudoRSPrefix))
				break
			}
		}
		p.out = append(p.out, p.held[:start]...)
		p.count++
		p.out = append(p.out, p.handler.prompt(p.count)...)
		p.held = p.held[end:]
		if wrapped {
			p.dropNL = true
			p.dropLeadingNL()
		}
	}

	if keep == 0 && p.err == nil {
		keep = max(partialSuffix(p.held, p.prompt), partialSuffix(p.held, p.wrapped), partialSuffix(p.held, p.start))
	}
	p.out = append(p.out, p.held[:len(p.held)-keep]...)
	p.held = append([]byte(nil), p.held[len(p.held)-keep:]...)
}

// dropLeadingNL removes the newline sudo-rs writes after its prompt
func (p *promptReader) dropLeadingNL() {
	if !p.dropNL || len(p.held) == 0 {
		return
	}
	if p.held[0] == '\n' {
		p.held = p.held[1:]
	}
	p.dropNL = false
}

// partialSuffix returns the length of the longest end of data that's the start
// of prompt, but not all of it
func partialSuffix(data, prompt []byte) int {
	for k := min(len(data), len(prompt)-1); k > 0; k-- {
		if bytes.HasSuffix(data, prompt[:k]) {
			return k
		}
	}
	return 0
}

// becomeStdin writes to the stdin of the session of a command run with sudo:
// the password, when sudo prompts for it, then the env, when the script of the
// command starts. It closes stdin when there's nothing more to write, and when
// the script doesn't start in time, as sudo may then be waiting for something
// that sake doesn't know to answer, like a verification code.
//
// The writes are all made by the reader of stderr, after disarm, so they never
// overlap with the close of the timer.
type becomeStdin struct {
	w      io.WriteCloser
	become *Become
	env    string

	mu       sync.Mutex // guards the fields below
	timer    *time.Timer
	armed    bool
	timedOut bool
	reported bool // that it timed out
}

func newBecomeStdin(w io.WriteCloser, become *Become, env string) *becomeStdin {
	return &becomeStdin{w: w, become: become, env: env}
}

func (s *becomeStdin) handler() promptHandler {
	return promptHandler{prompt: s.prompt, start: s.start, end: s.end}
}

// arm starts the time the script has to start in
func (s *becomeStdin) arm() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armed = true
	var timer *time.Timer
	timer = time.AfterFunc(becomeStartTimeout, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// Not if it was disarmed or armed again while this waited
		if s.armed && s.timer == timer {
			s.timedOut = true
			_ = s.w.Close()
		}
	})
	s.timer = timer
}

// disarm stops the timer, and returns false if it already closed stdin
func (s *becomeStdin) disarm() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armed = false
	if s.timer != nil {
		s.timer.Stop()
	}
	return !s.timedOut
}

// timeoutMessage returns what to show if stdin was closed, once
func (s *becomeStdin) timeoutMessage() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.timedOut || s.reported {
		return ""
	}
	s.reported = true
	return fmt.Sprintf("sake: sudo didn't start the command as %s within %v, it may be asking for something other than the password\n", s.become.User, becomeStartTimeout)
}

// prompt answers the first prompt of sudo with the password, when there is one,
// and else returns a message to show in place of the prompt. It closes stdin
// then, so sudo gives up instead of waiting for a password that never comes.
func (s *becomeStdin) prompt(n int) string {
	if !s.disarm() {
		return s.timeoutMessage()
	}

	switch {
	case n == 1 && s.become.Password != "":
		if _, err := io.WriteString(s.w, s.become.Password+"\n"); err != nil {
			_ = s.w.Close()
			return fmt.Sprintf("sake: couldn't send the password to become %s: %v\n", s.become.User, err)
		}
		s.arm()
		return ""
	case s.become.Password != "":
		_ = s.w.Close()
		return fmt.Sprintf("sake: sudo didn't accept the password to become %s\n", s.become.User)
	case s.become.Empty:
		_ = s.w.Close()
		return fmt.Sprintf("sake: sudo needs a password to become %s, but the one given is empty\n", s.become.User)
	case s.become.CantAsk:
		_ = s.w.Close()
		return fmt.Sprintf("sake: sudo needs a password to become %s, and sake can't ask for it here, set become_password or allow sudo without one (NOPASSWD)\n", s.become.User)
	default:
		_ = s.w.Close()
		return fmt.Sprintf("sake: sudo needs a password to become %s, set become_password or become_ask_pass, or allow sudo without one (NOPASSWD)\n", s.become.User)
	}
}

// start sends the env to the script, which waits for it
func (s *becomeStdin) start() string {
	if !s.disarm() {
		return s.timeoutMessage()
	}

	_, err := io.WriteString(s.w, s.env)
	_ = s.w.Close()
	if err != nil {
		return fmt.Sprintf("sake: couldn't send the env of the command: %v\n", err)
	}
	return ""
}

func (s *becomeStdin) end() string {
	s.disarm()
	return s.timeoutMessage()
}
