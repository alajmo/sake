// TODO: Refactor
package core

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gobwas/glob"
	"github.com/kevinburke/ssh_config"
)

// SSHConfig is a user's ssh config
type SSHConfig struct {
	// The hosts that have a Host section of their own, with the settings of
	// the wildcard sections that match them
	Hosts map[string]Endpoint

	// The IdentityAgent of the wildcard sections, in the file's order
	agents []patternAgent
}

type patternAgent struct {
	pattern glob.Glob
	agent   string
}

// IdentityAgent returns the IdentityAgent ssh uses for host, or "" if none is
// set. Unlike the other settings, it also comes from a wildcard section, like
// Host *, for a host without a section of its own, as ssh does.
func (c *SSHConfig) IdentityAgent(host string) string {
	if e, ok := c.Hosts[host]; ok {
		return e.IdentityAgent
	}
	for _, a := range c.agents {
		if a.pattern.Match(host) {
			return a.agent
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
	endpoints, wildcards, err := parseReader(r, path)
	if err != nil {
		return nil, err
	}

	config := &SSHConfig{Hosts: make(map[string]Endpoint)}
	for _, e := range endpoints {
		config.Hosts[e.Name] = *e
	}

	if err := wildcards.forEach(func(k string, v hostinfo, err error) error {
		if err != nil || v.IdentityAgent == "" {
			return err
		}
		g, err := glob.Compile(k)
		if err != nil {
			return fmt.Errorf("%s: invalid Host: %q: %w", path, k, err)
		}
		config.agents = append(config.agents, patternAgent{pattern: g, agent: v.IdentityAgent})
		return nil
	}); err != nil {
		return nil, err
	}

	return config, nil
}

// parseReader reads and parses the given reader, and returns the hosts and the
// wildcard sections
func parseReader(r io.Reader, cfg string) ([]*Endpoint, *hostinfoMap, error) {
	infos, err := parseInternal(r, cfg)
	if err != nil {
		return nil, nil, err
	}

	wildcards, hosts := split(infos)

	endpoints := make([]*Endpoint, 0, infos.length())
	if err := hosts.forEach(func(name string, info hostinfo, err error) error {
		if err != nil {
			return err
		}
		if err := wildcards.forEach(func(k string, v hostinfo, err error) error {
			if err != nil {
				return err
			}

			g, err := glob.Compile(k)
			if err != nil {
				return fmt.Errorf("%s: invalid Host: %q: %w", cfg, k, err)
			}

			if g.Match(name) || (info.HostName != "" && g.Match(info.HostName)) {
				info = mergeHostinfo(info, v)
			}

			return nil
		}); err != nil {
			return err
		}

		endpoints = append(endpoints, &Endpoint{
			Name:          name,
			HostName:      firstNonEmpty(info.HostName, name),
			Port:          info.Port,
			User:          info.User,
			ProxyJump:     info.ProxyJump,
			IdentityFiles: info.IdentityFiles,
			IdentityAgent: info.IdentityAgent,
			ForwardAgent:  StringToBool(info.ForwardAgent),
			RequestTTY:    StringToBool(info.RequestTTY),
			RemoteCommand: info.RemoteCommand,
			SetEnv:        info.SetEnv,
			SendEnv:       info.SendEnv,
		})
		return nil
	}); err != nil {
		return nil, nil, err
	}

	return endpoints, wildcards, nil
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
	ForwardAgent  bool
	RequestTTY    bool
	RemoteCommand string
	SendEnv       []string
	SetEnv        []string
	IdentityFiles []string
	IdentityAgent string
}

type hostinfo struct {
	HostName      string
	Port          string
	User          string
	ProxyJump     string
	ForwardAgent  string
	RequestTTY    string
	RemoteCommand string
	SendEnv       []string
	SetEnv        []string
	IdentityFiles []string
	IdentityAgent string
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

func parseInternal(r io.Reader, cfg string) (*hostinfoMap, error) {
	bts, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}
	var rb bytes.Buffer
	for _, line := range bytes.Split(bts, []byte("\n")) {
		if bytes.HasPrefix(bytes.TrimSpace(bytes.ToLower(line)), []byte("match")) {
			continue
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

	for _, h := range config.Hosts {
		for _, pattern := range h.Patterns {
			name := pattern.String()
			info, _ := infos.get(name)
			for _, n := range h.Nodes {
				node := strings.TrimSpace(n.String())
				if node == "" {
					continue // ignore empty nodes
				}

				if strings.HasPrefix(node, "#") {
					continue
				}

				parts := strings.SplitN(node, " ", 2)
				if len(parts) != 2 {
					return nil, fmt.Errorf("%s: invalid node on app %q: %q", cfg, name, node)
				}

				key := strings.ToLower(strings.TrimSpace(parts[0]))
				value := strings.TrimSpace(parts[1])

				switch key {
				case "hostname":
					info.HostName = value
				case "user":
					info.User = value
				case "port":
					info.Port = value
				case "proxyjump":
					info.ProxyJump = value
				case "identityfile":
					info.IdentityFiles = append(info.IdentityFiles, value)
				case "identityagent":
					// ssh uses the first value it finds
					if info.IdentityAgent == "" {
						info.IdentityAgent = unquote(value)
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
					// TODO: Handle glob (Include supports dir/* format)
					if strings.Contains(value, "*") {
						continue
					}

					path, err := ExpandPath(value)
					if err != nil {
						return nil, err
					}
					included, err := parseFileInternal(path)
					if err != nil {
						return nil, err
					}
					infos.set(name, info)
					infos = merge(infos, included)
					info, _ = infos.get(name)
				}
			}

			infos.set(name, info)
		}
	}

	return infos, nil
}

func split(m *hostinfoMap) (*hostinfoMap, *hostinfoMap) {
	wildcards := newHostinfoMap()
	hosts := newHostinfoMap()
	_ = m.forEach(func(k string, v hostinfo, _ error) error {
		// FWIW the lib always returns at least one * section... no idea why.
		if strings.Contains(k, "*") {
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
	if h1.ProxyJump != "" {
		h2.ProxyJump = h1.ProxyJump
	}

	h2.IdentityFiles = append(h2.IdentityFiles, h1.IdentityFiles...)
	if h1.IdentityAgent != "" {
		h2.IdentityAgent = h1.IdentityAgent
	}
	if h1.ForwardAgent != "" {
		h2.ForwardAgent = h1.ForwardAgent
	}
	if h1.RequestTTY != "" {
		h2.RequestTTY = h1.RequestTTY
	}
	if h1.RemoteCommand != "" {
		h2.RemoteCommand = h1.RemoteCommand
	}
	h2.SendEnv = append(h2.SendEnv, h1.SendEnv...)
	h2.SetEnv = append(h2.SetEnv, h1.SetEnv...)

	return h2
}

func parseFileInternal(path string) (*hostinfoMap, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open config: %w", err)
	}
	defer func() { _ = f.Close() }()
	return parseInternal(f, path)
}

// unquote removes the double quotes around a value, which ssh allows for a
// value with spaces, like a path
func unquote(value string) string {
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		return value[1 : len(value)-1]
	}
	return value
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
