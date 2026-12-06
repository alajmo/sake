package run

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
)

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

// sudo-rs writes a custom prompt as "[sudo: <prompt>] Password: ", followed by
// a newline, where sudo writes just the prompt
const (
	sudoRSPrefix = "[sudo: "
	sudoRSSuffix = "] Password: "
)

// promptReader reads the stderr of a command run with sudo -S, and answers the
// prompt of sudo: it removes the prompt from what it returns, with the text
// sudo-rs puts around it, and calls onPrompt with how many prompts there have
// been, for what to show instead.
type promptReader struct {
	r        io.Reader
	prompt   []byte
	wrapped  []byte // the prompt as sudo-rs writes it
	onPrompt func(n int) string

	buf    []byte
	held   []byte // read, but could be the start of a prompt
	out    []byte // to return
	err    error
	count  int
	dropNL bool // the next byte is the newline sudo-rs writes after its prompt
}

func newPromptReader(r io.Reader, prompt string, onPrompt func(n int) string) *promptReader {
	return &promptReader{
		r:        r,
		prompt:   []byte(prompt),
		wrapped:  []byte(sudoRSPrefix + prompt + sudoRSSuffix),
		onPrompt: onPrompt,
		buf:      make([]byte, 4096),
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
		p.dropLeadingNL()

		keep := 0
		for {
			i := bytes.Index(p.held, p.prompt)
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
			p.out = append(p.out, p.onPrompt(p.count)...)
			p.held = p.held[end:]
			if wrapped {
				p.dropNL = true
				p.dropLeadingNL()
			}
		}

		// Keep the end that could be the start of the prompt, if the rest of it
		// comes in the next read
		if keep == 0 && p.err == nil {
			keep = max(partialSuffix(p.held, p.prompt), partialSuffix(p.held, p.wrapped))
		}
		p.out = append(p.out, p.held[:len(p.held)-keep]...)
		p.held = append([]byte(nil), p.held[len(p.held)-keep:]...)
	}

	n := copy(b, p.out)
	p.out = p.out[n:]
	return n, nil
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

// becomeAnswer is what answers the prompts of sudo for a command: the first
// one with the password, when there is one, and a message in place of the
// prompt otherwise. It closes stdin after it answers, so sudo gives up at the
// next prompt, instead of waiting for a password that never comes.
func becomeAnswer(stdin io.WriteCloser, become *Become) func(n int) string {
	return func(n int) string {
		switch {
		case n == 1 && become.Password != "":
			_, err := io.WriteString(stdin, become.Password+"\n")
			_ = stdin.Close()
			if err != nil {
				return fmt.Sprintf("sake: couldn't send the password for %s: %v\n", become.User, err)
			}
			return ""
		case become.Password != "":
			_ = stdin.Close()
			return fmt.Sprintf("sake: sudo didn't accept the password for %s\n", become.User)
		case become.CantAsk:
			_ = stdin.Close()
			return fmt.Sprintf("sake: sudo needs a password for %s, and sake can't ask for it here, set become_password or allow sudo without one (NOPASSWD)\n", become.User)
		default:
			_ = stdin.Close()
			return fmt.Sprintf("sake: sudo needs a password for %s, set become_password or become_ask_pass, or allow sudo without one (NOPASSWD)\n", become.User)
		}
	}
}
