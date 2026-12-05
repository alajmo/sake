package core

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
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

// maxIncludeDepth is how deep ssh follows Include
const maxIncludeDepth = 16

// scanAgents reads the sections of an ssh config that set IdentityAgent, in
// the file's order, as ssh reads them. It's apart from the rest of the
// parsing, as ssh takes the first value it finds, where sake's merge of the
// sections lets a host's own section win.
func scanAgents(content []byte, conditions [][]string, depth int) ([]agentSection, error) {
	var sections []agentSection
	current := agentSection{conditions: conditions}
	flush := func() {
		if current.agent != "" {
			sections = append(sections, current)
		}
	}

	scanner := bufio.NewScanner(bytes.NewReader(content))
	for scanner.Scan() {
		key, args := splitConfigLine(scanner.Text())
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
			if depth >= maxIncludeDepth {
				return nil, fmt.Errorf("ssh config: Include nested too deep")
			}
			// The included sections only apply where this section does
			flush()
			for _, pattern := range configFields(args) {
				paths, err := includePaths(pattern)
				if err != nil {
					return nil, err
				}
				for _, path := range paths {
					included, err := os.ReadFile(path)
					if err != nil {
						return nil, fmt.Errorf("failed to open config: %w", err)
					}
					inner, err := scanAgents(included, current.conditions, depth+1)
					if err != nil {
						return nil, err
					}
					if current.match {
						continue
					}
					sections = append(sections, inner...)
				}
			}
			// The lines after the Include belong to this section again
			current = agentSection{conditions: current.conditions, match: current.match}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	flush()
	return sections, nil
}

func appendCondition(conditions [][]string, patterns []string) [][]string {
	return append(append([][]string{}, conditions...), patterns)
}

// includePaths returns the files an Include names: ~ is the home directory, a
// relative path is in ~/.ssh, and it can be a glob
func includePaths(pattern string) ([]string, error) {
	path := pattern
	if path == "~" || strings.HasPrefix(path, "~/") {
		expanded, err := expandHome(path)
		if err != nil {
			return nil, err
		}
		path = expanded
	} else if !filepath.IsAbs(path) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("failed to expand path: %q: %w", pattern, err)
		}
		path = filepath.Join(home, ".ssh", path)
	}
	matches, err := filepath.Glob(path)
	if err != nil {
		return nil, fmt.Errorf("ssh config: invalid Include %q: %w", pattern, err)
	}
	return matches, nil
}

func expandHome(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to expand path: %q: %w", path, err)
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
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
// keep blanks in an argument
func configFields(args string) []string {
	var fields []string
	var field strings.Builder
	inField, quoted := false, false
	for _, c := range args {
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
