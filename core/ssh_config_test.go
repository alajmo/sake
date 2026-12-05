package core

import (
	"strings"
	"testing"
)

func TestSSHConfigIdentityAgent(t *testing.T) {
	// The config of #64, where only Host * sets the 1Password agent, with
	// a quoted path that has a space, and named hosts that override it
	content := `
Host own
  HostName 10.0.0.1
  IdentityAgent ~/own.sock

Host inherits
  HostName 10.0.0.2

Host off
  IdentityAgent none

Host *
     IdentityAgent "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
     IdentityAgent ~/second.sock
`
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}

	onePassword := "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
	tests := []struct {
		host string
		want string
	}{
		// Without a Host section of its own, as in #64
		{"test.zone.corp", onePassword},
		{"own", "~/own.sock"},
		{"inherits", onePassword},
		{"off", "none"},
	}
	for _, tt := range tests {
		if got := config.IdentityAgent(tt.host); got != tt.want {
			t.Errorf("IdentityAgent(%q) = %q, want %q", tt.host, got, tt.want)
		}
	}

	// Only IdentityAgent comes from a wildcard section for a host without
	// one of its own
	if _, ok := config.Hosts["test.zone.corp"]; ok {
		t.Error("a host without a Host section is in Hosts")
	}
}

// A wildcard section only gives its IdentityAgent to the hosts it matches
func TestSSHConfigIdentityAgentPattern(t *testing.T) {
	content := "Host *.lab\n  IdentityAgent \"${HOME}/lab.sock\"\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{"vm.lab": "${HOME}/lab.sock", "vm.home": ""} {
		if got := config.IdentityAgent(host); got != want {
			t.Errorf("IdentityAgent(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestSSHConfigWithoutIdentityAgent(t *testing.T) {
	config, err := parseSSHConfig(strings.NewReader("Host a\n  User root\n"), "config")
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"a", "b"} {
		if got := config.IdentityAgent(host); got != "" {
			t.Errorf("IdentityAgent(%q) = %q, want none", host, got)
		}
	}
}
