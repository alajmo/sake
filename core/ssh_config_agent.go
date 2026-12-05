package core

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// agentSection is a Host or Match section of an ssh config, with the
// IdentityAgent it sets
type agentSection struct {
	// Each list must match the host: the section's own patterns, and those of
	// the sections that Include it. A list matches if one of its patterns
	// does and none of its negated (!) ones does.
	conditions [][]string
	// A Match section, which never applies, as its criteria aren't evaluated,
	// unless it's Match all
	match bool
	// The first IdentityAgent of the section
	agent string
}

// scanAgents reads the sections of an ssh config that set IdentityAgent, in
// the file's order, as ssh reads them. It's apart from the rest of the
// parsing, as ssh takes the first value it finds, where sake's merge of the
// sections lets a host's own section win. An Include it can't read is
// skipped, so the agent never fails the parse, and at worst a server uses
// SSH_AUTH_SOCK.
func scanAgents(content []byte, conditions [][]string, in *includes) []agentSection {
	var sections []agentSection
	current := agentSection{conditions: conditions}
	flush := func() {
		if current.agent != "" {
			sections = append(sections, current)
		}
	}

	for _, line := range bytes.Split(content, []byte("\n")) {
		key, args := splitConfigLine(string(line))
		switch key {
		case "host":
			flush()
			current = agentSection{conditions: appendCondition(conditions, configFields(args))}
		case "match":
			flush()
			all := strings.EqualFold(strings.TrimSpace(args), "all")
			current = agentSection{conditions: appendCondition(conditions, []string{"*"}), match: !all}
		case "identityagent":
			if current.agent == "" {
				if fields := configFields(args); len(fields) > 0 {
					current.agent = fields[0]
				}
			}
		case "include":
			if current.match {
				continue
			}
			// The included sections only apply where this section does
			flush()
			in.read(args, func(_ string, included []byte) {
				sections = append(sections, scanAgents(included, current.conditions, in)...)
			})
			// The lines after the Include belong to this section again
			current = agentSection{conditions: current.conditions, match: current.match}
		}
	}
	flush()
	return sections
}

func appendCondition(conditions [][]string, patterns []string) [][]string {
	return append(append([][]string{}, conditions...), patterns)
}

// maxIncludeDepth is how deep ssh follows Include
const maxIncludeDepth = 16

// includes reads the files an ssh config includes, for both readers
type includes struct {
	// Where a relative Include is: ~/.ssh for a user's config, /etc/ssh for
	// the system's, "" if unknown
	baseDir string
	// The files being read, the config and the Includes that lead to the
	// current one, to skip an Include of one of them
	open []string
}

// newIncludes returns the includes of the ssh config at path
func newIncludes(path string) *includes {
	in := &includes{}
	if abs, err := filepath.Abs(path); err == nil {
		in.open = []string{abs}
		if filepath.Dir(abs) == "/etc/ssh" {
			in.baseDir = "/etc/ssh"
		}
	}
	if in.baseDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			in.baseDir = filepath.Join(home, ".ssh")
		}
	}
	return in
}

// read calls fn with each file the arguments of an Include name, as ssh reads
// them: ~ is the home directory, a relative path is in baseDir, and a path
// can be a glob. A file that can't be read, like a directory, is skipped, as
// is one already being read, an Include loop, and Includes nested deeper
// than ssh follows, so an Include never fails the parse.
func (in *includes) read(args string, fn func(path string, content []byte)) {
	if len(in.open) > maxIncludeDepth {
		return
	}
	for _, pattern := range configFields(args) {
		path := pattern
		if path == "~" || strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				continue
			}
			path = filepath.Join(home, strings.TrimPrefix(path, "~"))
		} else if !filepath.IsAbs(path) {
			if in.baseDir == "" {
				continue
			}
			path = filepath.Join(in.baseDir, path)
		}

		matches, err := filepath.Glob(path)
		if err != nil {
			continue
		}
		for _, match := range matches {
			if slices.Contains(in.open, match) {
				continue
			}
			content, err := os.ReadFile(match)
			if err != nil {
				continue
			}
			in.open = append(in.open, match)
			fn(match, content)
			in.open = in.open[:len(in.open)-1]
		}
	}
}

// splitConfigLine returns the lowercased keyword of an ssh config line and its
// arguments. The keyword ends at a blank or =, as in ssh.
func splitConfigLine(line string) (string, string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", ""
	}
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return strings.ToLower(line), ""
	}
	key := strings.ToLower(line[:end])
	args := strings.TrimLeft(line[end:], " \t")
	if strings.HasPrefix(args, "=") {
		args = strings.TrimLeft(args[1:], " \t")
	}
	return key, args
}

// configFields splits ssh config arguments on blanks, where double quotes
// keep blanks in an argument. An argument that starts with # starts a
// comment, which ends them, as in ssh.
func configFields(args string) []string {
	var fields []string
	var field strings.Builder
	inField, quoted := false, false
	for _, c := range args {
		if c == '#' && !inField && !quoted {
			break
		}
		switch {
		case c == '"':
			quoted = !quoted
			inField = true
		case (c == ' ' || c == '\t') && !quoted:
			if inField {
				fields = append(fields, field.String())
				field.Reset()
				inField = false
			}
		default:
			field.WriteRune(c)
			inField = true
		}
	}
	if inField {
		fields = append(fields, field.String())
	}
	return fields
}

// matchesHost reports whether the section applies to host
func (s agentSection) matchesHost(host string) bool {
	if s.match {
		return false
	}
	for _, patterns := range s.conditions {
		if !matchPatternList(patterns, host) {
			return false
		}
	}
	return true
}

// matchPatternList reports whether host matches one of the patterns and none
// of the negated ones, ignoring case, as ssh matches Host patterns
func matchPatternList(patterns []string, host string) bool {
	host = strings.ToLower(host)
	matched := false
	for _, pattern := range patterns {
		pattern = strings.ToLower(pattern)
		if negated := strings.HasPrefix(pattern, "!"); negated {
			if matchPattern(pattern[1:], host) {
				return false
			}
		} else if matchPattern(pattern, host) {
			matched = true
		}
	}
	return matched
}

// matchPattern matches s against a pattern where * is any number of
// characters and ? one character
func matchPattern(pattern, s string) bool {
	for len(pattern) > 0 {
		switch pattern[0] {
		case '*':
			pattern = strings.TrimLeft(pattern, "*")
			if pattern == "" {
				return true
			}
			for i := 0; i <= len(s); i++ {
				if matchPattern(pattern, s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if s == "" {
				return false
			}
			pattern, s = pattern[1:], s[1:]
		default:
			if s == "" || pattern[0] != s[0] {
				return false
			}
			pattern, s = pattern[1:], s[1:]
		}
	}
	return s == ""
}
