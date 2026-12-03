package misc

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rivo/tview"
)

// Every string of up to 6 characters from these, written escaped, is shown as is
func TestEscapeShowsTextAsIs(t *testing.T) {
	view := tview.NewTextView().SetDynamicColors(true)
	alphabet := []string{"[", "]", "a", "!", "\n"}

	var check func(s string, n int)
	check = func(s string, n int) {
		view.SetText(Escape(s))
		if shown := view.GetText(true); shown != s {
			t.Fatalf("%q is shown as %q", s, shown)
		}
		if n == 0 {
			return
		}
		for _, c := range alphabet {
			check(s+c, n-1)
		}
	}
	check("", 6)
}

// Output with ANSI escape sequences, written through an ANSIWriter as in the
// TUI, is shown without them, also when it's split over two writes
func TestEscapeWriterWithANSI(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"[ok] done\n", "[ok] done\n"},
		{"\x1b[31m[red]\x1b[0m not red\n", "[red] not red\n"},
		{"[\x1b[32m  OK  \x1b[0m] Started\n", "[  OK  ] Started\n"},
		{"[1,2,[]]\n", "[1,2,[]]\n"},
		{"if [ -f x ]; then\n", "if [ -f x ]; then\n"},
		{"\"items\": [\n  {\"tags\": []}\n]\n", "\"items\": [\n  {\"tags\": []}\n]\n"},
		// Erase line isn't written as a tag, so "[ok]" still is one
		{"[ok\x1b[K] done\n", "[ok] done\n"},
		// Next line is written as a newline
		{"[\x1b[E[]\n", "[\n[]\n"},
		// Reset is written as a tag
		{"[a\x1bc[]\n", "[a[]\n"},
		// A hyperlink isn't shown
		{"\x1b]8;;https://example.com\x1b\\[link]\x1b]8;;\x1b\\\n", "[link]\n"},
		// Characters of 2, 3 and 4 bytes, split anywhere
		{"é [✓] 日本 😀\n", "é [✓] 日本 😀\n"},
	}

	for _, tt := range tests {
		for i := 0; i <= len(tt.in); i++ {
			view := tview.NewTextView().SetDynamicColors(true)
			writer := NewEscapeWriter(tview.ANSIWriter(view))
			for _, part := range []string{tt.in[:i], tt.in[i:]} {
				n, err := writer.Write([]byte(part))
				if n != len(part) || err != nil {
					t.Fatalf("Write(%q) = %d, %v, want %d, nil", part, n, err, len(part))
				}
			}
			if shown := view.GetText(true); shown != tt.want {
				t.Errorf("%q split at %d is shown as %q, want %q", tt.in, i, shown, tt.want)
			}
		}

		// One byte per write
		view := tview.NewTextView().SetDynamicColors(true)
		writer := NewEscapeWriter(tview.ANSIWriter(view))
		for i := range len(tt.in) {
			_, _ = writer.Write([]byte{tt.in[i]})
		}
		if shown := view.GetText(true); shown != tt.want {
			t.Errorf("%q written a byte at a time is shown as %q, want %q", tt.in, shown, tt.want)
		}
	}
}

// Commands on several servers write to the same writer at the same time
func TestEscapeWriterConcurrentWrites(t *testing.T) {
	view := tview.NewTextView().SetDynamicColors(true)
	writer := NewEscapeWriter(NewThreadSafeWriter(view))

	var wg sync.WaitGroup
	for server := 0; server < 4; server++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for line := 0; line < 50; line++ {
				_, _ = fmt.Fprintf(writer, "server-%d | [ok] line %d\n", server, line)
			}
		}()
	}
	wg.Wait()

	shown := view.GetText(true)
	for server := 0; server < 4; server++ {
		for line := 0; line < 50; line++ {
			want := fmt.Sprintf("server-%d | [ok] line %d\n", server, line)
			if !strings.Contains(shown, want) {
				t.Fatalf("%q isn't shown", want)
			}
		}
	}
}

// While a draw blocks (the TUI suspended in $EDITOR or ssh), draw requests
// don't add goroutines, and the last request is drawn once it's done
func TestDrawerWithBlockedDraw(t *testing.T) {
	requests := make(chan struct{}, 1)
	unblock := make(chan struct{})
	var draws atomic.Int32
	draw := func() {
		draws.Add(1)
		<-unblock
	}
	go drawer(requests, time.Millisecond, draw)

	request(requests)
	for draws.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	before := runtime.NumGoroutine()
	for range 200 {
		request(requests)
		time.Sleep(time.Millisecond)
	}
	if added := runtime.NumGoroutine() - before; added > 0 {
		t.Errorf("draw requests during a blocked draw added %d goroutines", added)
	}

	close(unblock)
	for deadline := time.Now().Add(5 * time.Second); draws.Load() < 2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the request made during the blocked draw isn't drawn")
		}
	}
}

// Without colors, ANSI escape sequences are left out, split anywhere, and
// text that looks like a tag is still shown as is
func TestEscapeWriterWithoutColors(t *testing.T) {
	in := "\x1b[31m[red]\x1b[0m done \x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\\n"
	for i := 0; i <= len(in); i++ {
		view := tview.NewTextView().SetDynamicColors(true)
		writer := NewEscapeWriter(tview.ANSIWriter(view)).WithoutColors()
		_, _ = writer.Write([]byte(in[:i]))
		_, _ = writer.Write([]byte(in[i:]))
		if shown, tagged := view.GetText(true), view.GetText(false); shown != "[red] done link\n" || tagged != "[red[] done link\n" {
			t.Fatalf("split at %d is shown as %q (%q), want [red] done link, without tags", i, shown, tagged)
		}
	}
}
