package run

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestPromptReader(t *testing.T) {
	const prompt = "[sake-become-0123456789abcdef]"

	tests := []struct {
		name    string
		input   string
		want    string
		prompts int
	}{
		{"no prompt", "hello\nworld\n", "hello\nworld\n", 0},
		{"only the prompt", prompt, "<1>", 1},
		{"in the output", "a\n" + prompt + "b\n", "a\n<1>b\n", 1},
		{"twice", prompt + "Sorry, try again.\n" + prompt, "<1>Sorry, try again.\n<2>", 2},
		{"start of a prompt", "[sake-become-0123 is not it\n", "[sake-become-0123 is not it\n", 0},
		{"ends with the start of one", "x [sake-bec", "x [sake-bec", 0},
		{"empty", "", "", 0},
		{"sudo-rs", "[sudo: " + prompt + "] Password: \nok\n", "<1>ok\n", 1},
		{"sudo-rs twice", "[sudo: " + prompt + "] Password: \nAuthentication failed, try again.\n[sudo: " + prompt + "] Password: \nsudo: no\n", "<1>Authentication failed, try again.\n<2>sudo: no\n", 2},
		{"sudo-rs without the newline", "a\n[sudo: " + prompt + "] Password: ", "a\n<1>", 1},
		{"sudo-rs prefix only", "[sudo: no prompt\n", "[sudo: no prompt\n", 0},
	}
	for _, tt := range tests {
		for name, wrap := range map[string]func(io.Reader) io.Reader{
			"whole":    func(r io.Reader) io.Reader { return r },
			"one byte": iotest.OneByteReader,
			"half":     iotest.HalfReader,
		} {
			prompts := 0
			r := newPromptReader(wrap(strings.NewReader(tt.input)), prompt, func(n int) string {
				prompts++
				return "<" + string(rune('0'+n)) + ">"
			})
			got, err := io.ReadAll(r)
			if err != nil {
				t.Fatalf("%s/%s: %v", tt.name, name, err)
			}
			if string(got) != tt.want || prompts != tt.prompts {
				t.Errorf("%s/%s: got %q with %d prompts, want %q with %d", tt.name, name, got, prompts, tt.want, tt.prompts)
			}
		}
	}
}

func TestPromptReaderKeepsReadError(t *testing.T) {
	r := newPromptReader(io.MultiReader(strings.NewReader("a"), iotest.ErrReader(io.ErrClosedPipe)), "[p]", nil)
	got, err := io.ReadAll(r)
	if string(got) != "a" || err != io.ErrClosedPipe {
		t.Errorf("got %q, %v", got, err)
	}
}

type closeBuffer struct {
	bytes.Buffer
	closed bool
}

func (c *closeBuffer) Close() error { c.closed = true; return nil }

func TestBecomeAnswer(t *testing.T) {
	// The first prompt gets the password, and stdin is closed
	stdin := &closeBuffer{}
	answer := becomeAnswer(stdin, &Become{User: "root", Password: "p w"})
	if got := answer(1); got != "" || stdin.String() != "p w\n" || !stdin.closed {
		t.Errorf("first prompt: %q, stdin %q, closed %v", got, stdin.String(), stdin.closed)
	}
	// A second one means it was wrong: it isn't sent again
	stdin = &closeBuffer{}
	answer = becomeAnswer(stdin, &Become{User: "root", Password: "p w"})
	if got := answer(2); !strings.Contains(got, "didn't accept the password for root") || stdin.Len() != 0 || !stdin.closed {
		t.Errorf("second prompt: %q, stdin %q, closed %v", got, stdin.String(), stdin.closed)
	}
	// No password
	stdin = &closeBuffer{}
	answer = becomeAnswer(stdin, &Become{User: "deploy", CantAsk: true})
	if got := answer(1); !strings.Contains(got, "can't ask for it here") || strings.Contains(got, "become_ask_pass") {
		t.Errorf("can't ask: %q", got)
	}
	stdin = &closeBuffer{}
	answer = becomeAnswer(stdin, &Become{User: "deploy"})
	if got := answer(1); !strings.Contains(got, "needs a password for deploy") || stdin.Len() != 0 || !stdin.closed {
		t.Errorf("no password: %q, stdin %q, closed %v", got, stdin.String(), stdin.closed)
	}
}
