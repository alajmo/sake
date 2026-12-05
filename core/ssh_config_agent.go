package core

import (
	"bytes"
	"cmp"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
)

// SSHTarget is what a Host or Match section of an ssh config is matched
// against
type SSHTarget struct {
	// The host as written, before HostName replaces it, which Host patterns
	// and Match originalhost match
	Host string
	// The host after HostName, which Match host matches, Host if empty
	HostName string
	// The remote user, which Match user matches
	User string
}

// condition reports whether a section applies to a target
type condition func(target SSHTarget) bool

// agentSection is a Host or Match section of an ssh config, with the
// IdentityAgent it sets
type agentSection struct {
	// Each must hold: the section's own, and those of the sections that
	// Include it
	conditions []condition
	// A Match section with a criterion that isn't evaluated, like exec,
	// which never applies
	skipped bool
	// The first IdentityAgent of the section
	agent string
}

// scanAgents reads the sections of an ssh config that set IdentityAgent, in
// the file's order, as ssh reads them. It's apart from the rest of the
// parsing, as ssh takes the first value it finds, where sake's merge of the
// sections lets a host's own section win. An Include it can't read is
// skipped, so the agent never fails the parse, and at worst a server uses
// SSH_AUTH_SOCK.
func scanAgents(content []byte, conditions []condition, in *includes) []agentSection {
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
			patterns := configFields(args)
			current = agentSection{conditions: appendCondition(conditions, func(target SSHTarget) bool {
				return matchPatternList(patterns, target.Host, true)
			})}
		case "match":
			flush()
			match, ok := matchCondition(configFields(args))
			current = agentSection{conditions: appendCondition(conditions, match), skipped: !ok}
		case "identityagent":
			if current.agent == "" {
				if fields := configFields(args); len(fields) > 0 {
					current.agent = fields[0]
				}
			}
		case "include":
			if current.skipped {
				continue
			}
			// The included sections only apply where this section does
			flush()
			in.read(args, func(_ string, included []byte) {
				sections = append(sections, scanAgents(included, current.conditions, in)...)
			})
			// The lines after the Include belong to this section again
			current = agentSection{conditions: current.conditions, skipped: current.skipped}
		}
	}
	flush()
	return sections
}

func appendCondition(conditions []condition, c condition) []condition {
	return append(slices.Clone(conditions), c)
}

// matchCondition returns the condition of a Match line's criteria, which
// must all hold, and false if one of them isn't evaluated. These are all,
// host (the HostName), originalhost (the host as written), user and
// localuser, each with a comma-separated pattern list and negated with !.
// The others, like exec, canonical and final, aren't.
func matchCondition(args []string) (condition, bool) {
	var criteria []condition
	for i := 0; i < len(args); i++ {
		name := strings.ToLower(args[i])
		negated := strings.HasPrefix(name, "!")
		name = strings.TrimPrefix(name, "!")
		if name == "all" {
			continue
		}

		if i+1 >= len(args) {
			return nil, false
		}
		i++
		patterns := strings.Split(args[i], ",")
		var c condition
		switch name {
		case "host":
			c = func(t SSHTarget) bool { return matchPatternList(patterns, cmp.Or(t.HostName, t.Host), true) }
		case "originalhost":
			c = func(t SSHTarget) bool { return matchPatternList(patterns, t.Host, true) }
		case "user":
			c = func(t SSHTarget) bool { return matchPatternList(patterns, t.User, false) }
		case "localuser":
			c = func(SSHTarget) bool {
				u, err := user.Current()
				return err == nil && matchPatternList(patterns, u.Username, false)
			}
		default:
			return nil, false
		}
		if negated {
			matched := c
			c = func(t SSHTarget) bool { return !matched(t) }
		}
		criteria = append(criteria, c)
	}

	return func(t SSHTarget) bool {
		for _, c := range criteria {
			if !c(t) {
				return false
			}
		}
		return true
	}, true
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

// matches reports whether the section applies to target
func (s agentSection) matches(target SSHTarget) bool {
	if s.skipped {
		return false
	}
	for _, c := range s.conditions {
		if !c(target) {
			return false
		}
	}
	return true
}

// matchPatternList reports whether s matches one of the patterns and none of
// the negated ones, ignoring case if fold is set, as ssh matches hosts
func matchPatternList(patterns []string, s string, fold bool) bool {
	host := s
	if fold {
		host = strings.ToLower(host)
	}
	matched := false
	for _, pattern := range patterns {
		if fold {
			pattern = strings.ToLower(pattern)
		}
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
