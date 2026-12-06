// TODO: Refactor
package core

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/kevinburke/ssh_config"
)

// SSHConfig is a user's ssh config
type SSHConfig struct {
	// The hosts that have a Host section of their own, with the settings of
	// the wildcard sections that match them, by their name in lower case, as
	// ssh ignores case. Look a host up with Host.
	Hosts map[string]Endpoint

	// The sections that set IdentityAgent, in the file's order
	agents []agentSection

	// The wildcard sections, like Host *, in the file's order
	wildcards []wildcardSection
}

// wildcardSection is a Host section with a wildcard or a negated pattern
type wildcardSection struct {
	patterns []string
	info     hostinfo
}

// Host returns the settings of a host that has a Host section of its own,
// and empty settings for another host
func (c *SSHConfig) Host(name string) Endpoint {
	return c.Hosts[strings.ToLower(name)]
}

// Resolve returns the settings of a host, like Host does, and for a host
// without a Host section of its own, those of the wildcard sections that
// match it, as ssh gives them, like User and IdentityFile from Host *
func (c *SSHConfig) Resolve(name string) Endpoint {
	if endpoint, ok := c.Hosts[strings.ToLower(name)]; ok {
		return endpoint
	}

	var info hostinfo
	for _, section := range c.wildcards {
		if matchPatternList(section.patterns, name, true) {
			info = mergeHostinfo(info, section.info)
		}
	}
	return newEndpoint(name, info)
}

// IdentityAgentFor returns the IdentityAgent ssh uses for target, or "" if
// none is set. Unlike the other settings, it's read as ssh reads it: the
// first value of the sections that match, in the file's order, also from a
// wildcard section like Host * for a host without a section of its own, and
// from a Match block whose criteria are evaluated.
func (c *SSHConfig) IdentityAgentFor(target SSHTarget) string {
	for _, section := range c.agents {
		if section.matches(target) {
			return section.agent
		}
	}
	return ""
}

// ParseSSHConfig reads and parses the file in the given path.
func ParseSSHConfig(path string) (*SSHConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open config: %w", err)
	}
	defer func() { _ = f.Close() }()

	return parseSSHConfig(f, path)
}

func parseSSHConfig(r io.Reader, path string) (*SSHConfig, error) {
	content, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	endpoints, wildcards, err := parseReader(bytes.NewReader(content), path, newIncludes(path))
	if err != nil {
		return nil, err
	}
	config := &SSHConfig{Hosts: make(map[string]Endpoint), wildcards: wildcards}
	for _, e := range endpoints {
		config.Hosts[e.Name] = *e
	}

	config.agents = scanAgents(content, nil, newIncludes(path))

	return config, nil
}

// parseReader reads and parses the given reader.
func parseReader(r io.Reader, cfg string, in *includes) ([]*Endpoint, []wildcardSection, error) {
	infos, err := parseInternal(r, cfg, in)
	if err != nil {
		return nil, nil, err
	}

	wildcards, hosts := split(infos)
	var sections []wildcardSection
	_ = wildcards.forEach(func(k string, v hostinfo, _ error) error {
		sections = append(sections, wildcardSection{patterns: strings.Fields(k), info: v})
		return nil
	})

	endpoints := make([]*Endpoint, 0, infos.length())
	if err := hosts.forEach(func(name string, info hostinfo, err error) error {
		if err != nil {
			return err
		}
		if err := wildcards.forEach(func(k string, v hostinfo, err error) error {
			if err != nil {
				return err
			}

			patterns := strings.Fields(k)
			if matchPatternList(patterns, name, true) || (info.HostName != "" && matchPatternList(patterns, info.HostName, true)) {
				info = mergeHostinfo(info, v)
			}

			return nil
		}); err != nil {
			return err
		}

		endpoint := newEndpoint(name, info)
		endpoints = append(endpoints, &endpoint)
		return nil
	}); err != nil {
		return nil, nil, err
	}

	return endpoints, sections, nil
}

// proxyCommand returns the ProxyCommand, "" for none, which turns off the one
// of a wildcard section, as in ssh
func proxyCommand(command string) string {
	if strings.EqualFold(command, "none") {
		return ""
	}
	return command
}

func newEndpoint(name string, info hostinfo) Endpoint {
	return Endpoint{
		Name:          name,
		HostName:      firstNonEmpty(info.HostName, name),
		Port:          info.Port,
		User:          info.User,
		ProxyJump:     info.ProxyJump,
		ProxyCommand:  proxyCommand(info.ProxyCommand),
		IdentityFiles: info.IdentityFiles,
		ForwardAgent:  StringToBool(info.ForwardAgent),
		RequestTTY:    StringToBool(info.RequestTTY),
		RemoteCommand: info.RemoteCommand,
		SetEnv:        info.SetEnv,
		SendEnv:       info.SendEnv,
	}
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

type Endpoint struct {
	Name          string
	HostName      string
	Port          string
	User          string
	ProxyJump     string
	ProxyCommand  string
	ForwardAgent  bool
	RequestTTY    bool
	RemoteCommand string
	SendEnv       []string
	SetEnv        []string
	IdentityFiles []string
}

type hostinfo struct {
	HostName      string
	Port          string
	User          string
	ProxyJump     string
	ProxyCommand  string
	ForwardAgent  string
	RequestTTY    string
	RemoteCommand string
	SendEnv       []string
	SetEnv        []string
	IdentityFiles []string
}

type hostinfoMap struct {
	inner map[string]hostinfo
	keys  []string
	lock  sync.Mutex
}

func (m *hostinfoMap) length() int {
	m.lock.Lock()
	defer m.lock.Unlock()
	return len(m.keys)
}

func (m *hostinfoMap) set(k string, v hostinfo) {
	m.lock.Lock()
	defer m.lock.Unlock()
	if _, ok := m.inner[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.inner[k] = v
}

func (m *hostinfoMap) get(k string) (hostinfo, bool) {
	m.lock.Lock()
	defer m.lock.Unlock()
	v, ok := m.inner[k]
	return v, ok
}

func (m *hostinfoMap) forEach(fn func(string, hostinfo, error) error) error {
	m.lock.Lock()
	defer m.lock.Unlock()
	var err error
	for _, k := range m.keys {
		err = fn(k, m.inner[k], err)
	}
	return err
}

func newHostinfoMap() *hostinfoMap {
	return &hostinfoMap{
		inner: map[string]hostinfo{},
	}
}

func parseInternal(r io.Reader, cfg string, in *includes) (*hostinfoMap, error) {
	bts, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}
	var rb bytes.Buffer
	// The patterns of each Host line, as the library drops the ! of a
	// negated one
	var hostLines [][]string
	for _, line := range bytes.Split(bts, []byte("\n")) {
		// The ssh_config library doesn't read Match, so a Match block becomes
		// a Host section: Match all applies to every host, and the others
		// to none, as their criteria aren't evaluated. Else the block's
		// settings would join the section before it.
		if key, args := splitConfigLine(string(line)); key == "match" {
			// Match all, and a comment after it
			if fields := configFields(args); len(fields) == 1 && strings.EqualFold(fields[0], "all") {
				line = []byte("Host *")
			} else {
				line = []byte("Host " + skippedMatchBlock)
			}
		}
		if key, args := splitConfigLine(string(line)); key == "host" {
			hostLines = append(hostLines, configFields(args))
		}
		if _, err := rb.Write(line); err != nil {
			return nil, fmt.Errorf("failed to parse: %w", err)
		}
		if _, err := rb.Write([]byte("\n")); err != nil {
			return nil, fmt.Errorf("failed to parse: %w", err)
		}
	}

	config, err := ssh_config.Decode(&rb)
	if err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	infos := newHostinfoMap()

	for i, h := range config.Hosts {
		// The library's first section is the implicit Host * before the
		// first Host line
		var patterns []string
		if i == 0 && len(config.Hosts) == len(hostLines)+1 {
			patterns = []string{"*"}
		} else if i > 0 && len(config.Hosts) == len(hostLines)+1 {
			patterns = hostLines[i-1]
		} else {
			for _, pattern := range h.Patterns {
				patterns = append(patterns, pattern.String())
			}
		}

		for _, name := range sectionKeys(patterns) {
			if name == skippedMatchBlock {
				continue
			}
			info, _ := infos.get(name)
			for _, n := range h.Nodes {
				node := strings.TrimSpace(n.String())
				if node == "" {
					continue // ignore empty nodes
				}

				if strings.HasPrefix(node, "#") {
					continue
				}

				// The keyword ends at a blank or =, as in ssh, which allows
				// User=root and User = root
				key, value := splitConfigLine(node)
				if value == "" {
					return nil, fmt.Errorf("%s: invalid node on app %q: %q", cfg, name, node)
				}

				// A value may be quoted, like a path with a blank, and a
				// trailing comment isn't part of it, as in ssh
				arg := func() (string, error) {
					if fields := configFields(value); len(fields) > 0 {
						return fields[0], nil
					}
					return "", fmt.Errorf("%s: invalid node on app %q: %q", cfg, name, node)
				}

				switch key {
				case "hostname", "user", "port", "proxyjump", "identityfile":
					a, err := arg()
					if err != nil {
						return nil, err
					}
					switch key {
					case "hostname":
						info.HostName = a
					case "user":
						info.User = a
					case "port":
						info.Port = a
					case "proxyjump":
						// It competes with ProxyCommand, as in ssh: whichever
						// is set first prevents the other
						if info.ProxyCommand == "" {
							info.ProxyJump = a
						}
					case "identityfile":
						info.IdentityFiles = append(info.IdentityFiles, a)
					}
				case "proxycommand":
					// The command is the rest of the line, quotes and all
					if info.ProxyJump == "" {
						info.ProxyCommand = value
					}
				case "forwardagent": // not used
					info.ForwardAgent = value
				case "requesttty": // not used
					info.RequestTTY = value
				case "remotecommand": // not used
					info.RemoteCommand = value
				case "sendenv": // not used
					info.SendEnv = append(info.SendEnv, value)
				case "setenv": // not used
					info.SetEnv = append(info.SetEnv, value)
				case "include":
					// A file that can't be parsed is skipped, as one that
					// can't be read is, so an Include never fails the parse
					infos.set(name, info)
					in.read(value, func(path string, content []byte) {
						if included, err := parseInternal(bytes.NewReader(content), path, in); err == nil {
							infos = merge(infos, included)
						}
					})
					info, _ = infos.get(name)
				}
			}

			infos.set(name, info)
		}
	}

	return infos, nil
}

// skippedMatchBlock is the Host a Match block that doesn't apply becomes
const skippedMatchBlock = "sake-skipped-match-block"

// sectionKeys returns the keys a Host section's settings are kept under, in
// lower case, as ssh ignores case: each host it names, unless it's also
// negated, and, if it has a wildcard (* or ?), its other patterns, negated
// ones included, together, which split sees as a wildcard section
func sectionKeys(patterns []string) []string {
	var keys, others []string
	wildcard := false
	for _, pattern := range patterns {
		pattern = strings.ToLower(pattern)
		switch {
		case strings.HasPrefix(pattern, "!"):
			others = append(others, pattern)
		case strings.ContainsAny(pattern, "*?"):
			others = append(others, pattern)
			wildcard = true
		case matchPatternList(patterns, pattern, true):
			keys = append(keys, pattern)
		}
	}
	if wildcard {
		keys = append(keys, strings.Join(others, " "))
	}
	return keys
}

func split(m *hostinfoMap) (*hostinfoMap, *hostinfoMap) {
	wildcards := newHostinfoMap()
	hosts := newHostinfoMap()
	_ = m.forEach(func(k string, v hostinfo, _ error) error {
		// A wildcard section's key has a wildcard, or a negated pattern
		// with a blank before it. The library always adds a Host * section.
		if strings.ContainsAny(k, "*? !") {
			wildcards.set(k, v)
			return nil
		}
		hosts.set(k, v)
		return nil
	})
	return wildcards, hosts
}

func merge(m1, m2 *hostinfoMap) *hostinfoMap {
	result := newHostinfoMap()

	_ = m1.forEach(func(k string, v hostinfo, _ error) error {
		vv, ok := m2.get(k)
		if !ok {
			result.set(k, v)
			return nil
		}
		result.set(k, mergeHostinfo(v, vv))
		return nil
	})

	_ = m2.forEach(func(k string, v hostinfo, _ error) error {
		if _, ok := m1.get(k); !ok {
			result.set(k, v)
		}
		return nil
	})
	return result
}

func mergeHostinfo(h1 hostinfo, h2 hostinfo) hostinfo {
	if h1.Port != "" {
		h2.Port = h1.Port
	}
	if h1.HostName != "" {
		h2.HostName = h1.HostName
	}
	if h1.User != "" {
		h2.User = h1.User
	}
	// ProxyJump and ProxyCommand compete, as in ssh: what h1 sets first
	// prevents the other of h2's
	if h1.ProxyJump != "" || h1.ProxyCommand != "" {
		h2.ProxyJump = h1.ProxyJump
		h2.ProxyCommand = h1.ProxyCommand
	}

	// h1 comes first, as its scalars win, and ssh tries the identity files in
	// the order it finds them
	h2.IdentityFiles = append(slices.Clone(h1.IdentityFiles), h2.IdentityFiles...)
	if h1.ForwardAgent != "" {
		h2.ForwardAgent = h1.ForwardAgent
	}
	if h1.RequestTTY != "" {
		h2.RequestTTY = h1.RequestTTY
	}
	if h1.RemoteCommand != "" {
		h2.RemoteCommand = h1.RemoteCommand
	}
	h2.SendEnv = append(slices.Clone(h1.SendEnv), h2.SendEnv...)
	h2.SetEnv = append(slices.Clone(h1.SetEnv), h2.SetEnv...)

	return h2
}

func ExpandPath(p string) (string, error) {
	if !strings.HasPrefix(p, "~/") {
		return p, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to expand path: %q: %w", p, err)
	}

	return filepath.Join(home, strings.TrimPrefix(p, "~/")), nil
}
