package core

import (
	"fmt"
	"runtime"
	"strings"
)

// SplitShell splits a shell setting, like `bash -e -c`, into the program and
// its arguments, the way a POSIX shell splits words: on blanks, with single
// quotes, double quotes and backslashes keeping blanks in a word. A remote
// shell parses the setting itself, so quoting a path with spaces, like
// `sh '/opt/my tools/wrap.sh'`, works the same locally and remotely. On
// Windows, where it separates paths, a backslash is kept as is.
func SplitShell(shell string) ([]string, error) {
	return splitShell(shell, runtime.GOOS != "windows")
}

// splitShell is SplitShell, with backslash escapes if escapes is set
func splitShell(shell string, escapes bool) ([]string, error) {
	var args []string
	var word strings.Builder
	inWord := false

	for i := 0; i < len(shell); i++ {
		c := shell[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				args = append(args, word.String())
				word.Reset()
				inWord = false
			}
		case c == '\\' && escapes:
			// A backslash-newline joins lines, and is left out
			if i+1 < len(shell) && shell[i+1] == '\n' {
				i++
				continue
			}
			inWord = true
			if i+1 < len(shell) {
				i++
				word.WriteByte(shell[i])
			}
		case c == '\'':
			inWord = true
			end := strings.IndexByte(shell[i+1:], '\'')
			if end < 0 {
				return nil, fmt.Errorf("the shell %q has an unterminated quote", shell)
			}
			word.WriteString(shell[i+1 : i+1+end])
			i += end + 1
		case c == '"':
			inWord = true
			closed := false
			for i++; i < len(shell); i++ {
				if shell[i] == '"' {
					closed = true
					break
				}
				// In double quotes a backslash only escapes these, and a
				// backslash-newline is left out
				if escapes && shell[i] == '\\' && i+1 < len(shell) {
					if shell[i+1] == '\n' {
						i++
						continue
					}
					if strings.IndexByte("\"\\$`", shell[i+1]) >= 0 {
						i++
					}
				}
				word.WriteByte(shell[i])
			}
			if !closed {
				return nil, fmt.Errorf("the shell %q has an unterminated quote", shell)
			}
		default:
			inWord = true
			word.WriteByte(c)
		}
	}
	if inWord {
		args = append(args, word.String())
	}

	if len(args) == 0 {
		return nil, fmt.Errorf("the shell %q has no program", shell)
	}
	return args, nil
}
