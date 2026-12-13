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
	startMarker := becomeStartMarker(prompt)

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
		{"started", "a\n" + startMarker + "b\n", "a\n<start>b\n", 0},
		{"a prompt, then started", prompt + startMarker + "b", "<1><start>b", 1},
		{"a prompt after the start is output", startMarker + "ps: " + prompt + " " + startMarker, "<start>ps: " + prompt + " " + startMarker, 0},
		{"sudo-rs, then started", "[sudo: " + prompt + "] Password: \n" + startMarker + "\nb", "<1><start>\nb", 1},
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
			r := newPromptReader(wrap(strings.NewReader(tt.input)), prompt, promptHandler{
				prompt: func(n int) string {
					prompts++
					return "<" + string(rune('0'+n)) + ">"
				},
				start: func() string { return "<start>" },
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
	r := newPromptReader(io.MultiReader(strings.NewReader("a"), iotest.ErrReader(io.ErrClosedPipe)), "[p]", promptHandler{})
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

func TestBecomeStdin(t *testing.T) {
	answers := func(stdin *closeBuffer, become *Become) *becomeStdin {
		return newBecomeStdin(stdin, become, "the env")
	}

	// The first prompt gets the password, and stdin stays open for the env
	stdin := &closeBuffer{}
	s := answers(stdin, &Become{User: "root", Password: "p w"})
	if got := s.prompt(1); got != "" || stdin.String() != "p w\n" || stdin.closed {
		t.Errorf("first prompt: %q, stdin %q, closed %v", got, stdin.String(), stdin.closed)
	}
	if got := s.start(); got != "" || stdin.String() != "p w\nthe env" || !stdin.closed {
		t.Errorf("start: %q, stdin %q, closed %v", got, stdin.String(), stdin.closed)
	}
	s.end()

	tests := []struct {
		name   string
		n      int
		become Become
		want   string
	}{
		// A second one means it was wrong: it isn't sent again
		{"wrong password", 2, Become{User: "root", Password: "p w"}, "didn't accept the password to become root"},
		{"no password", 1, Become{User: "deploy"}, "needs a password to become deploy, set become_password"},
		{"empty password", 1, Become{User: "deploy", Empty: true}, "but the one given is empty"},
		{"can't ask", 1, Become{User: "deploy", CantAsk: true}, "can't ask for it here"},
	}
	for _, tt := range tests {
		stdin := &closeBuffer{}
		if got := answers(stdin, &tt.become).prompt(tt.n); !strings.Contains(got, tt.want) || stdin.Len() != 0 || !stdin.closed {
			t.Errorf("%s: %q, stdin %q, closed %v", tt.name, got, stdin.String(), stdin.closed)
		}
	}
}

func TestBecomeEnv(t *testing.T) {
	got := becomeEnv([]string{"A=1", "my-var=2", "B=it's", "no value"})
	want := "\nsake-env\n" + `export A='1';export B='it'\''s';printf '%s\n' 'sake: skipping env my-var, not a valid name' >&2;__sake_env_ok=1`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
