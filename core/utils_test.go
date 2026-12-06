package core

import (
	"testing"

	"github.com/alajmo/sake/core/test"
)

func checkEqHost(t *testing.T, hostname string, defaultUser string, defaultPort uint16, wantedHost string, wantedUser string, wantedPort uint16) {
	foundUser, foundHost, foundPort, err := ParseHostName(hostname, defaultUser, defaultPort)
	test.CheckErr(t, err)

	if foundHost != wantedHost {
		t.Fatalf(`Wanted: %q, Found: %q`, wantedHost, foundHost)
	}
	if foundUser != wantedUser {
		t.Fatalf(`Wanted: %q, Found: %q`, wantedUser, foundUser)
	}
	if foundPort != wantedPort {
		t.Fatalf(`Wanted: %d, Found: %d`, wantedPort, foundPort)
	}
}

func TestHostSets(t *testing.T) {
	for hostname, want := range map[string][2]bool{
		"host":                    {false, false},
		"user@host":               {true, false},
		"host:22":                 {false, true},
		"user@host.com:22":        {true, true},
		"ssh://user@host:22":      {true, true},
		"[2001::10]:22":           {false, true},
		"user@[2001::10]":         {true, false},
		"2001:3984:3989::10":      {false, false},
		"user@2001:3984:3989::10": {true, false},
	} {
		if user, port := HostSets(hostname); user != want[0] || port != want[1] {
			t.Errorf("HostSets(%q) = %v, %v, want %v, %v", hostname, user, port, want[0], want[1])
		}
	}
}

func TestParseHostName(t *testing.T) {
	// IPv4
	checkEqHost(t, "192.168.0.1", "test", 33, "192.168.0.1", "test", 33)
	checkEqHost(t, "user@192.168.0.1", "test", 33, "192.168.0.1", "user", 33)
	checkEqHost(t, "192.168.0.1:44", "test", 33, "192.168.0.1", "test", 44)
	checkEqHost(t, "user@192.168.0.1:44", "test", 33, "192.168.0.1", "user", 44)

	// IPv6
	checkEqHost(t, "2001:3984:3989::10", "test", 33, "2001:3984:3989::10", "test", 33)
	checkEqHost(t, "user@2001:3984:3989::10", "test", 33, "2001:3984:3989::10", "user", 33)
	checkEqHost(t, "[2001:3984:3989::10]:44", "test", 33, "2001:3984:3989::10", "test", 44)
	checkEqHost(t, "user@[2001:3984:3989::10]:44", "test", 33, "2001:3984:3989::10", "user", 44)

	// Resolved hostname
	checkEqHost(t, "resolved", "test", 33, "resolved", "test", 33)
	checkEqHost(t, "resolved.com", "test", 33, "resolved.com", "test", 33)
	checkEqHost(t, "user@resolved", "test", 33, "resolved", "user", 33)
	checkEqHost(t, "resolved:44", "test", 33, "resolved", "test", 44)
	checkEqHost(t, "user@resolved:44", "test", 33, "resolved", "user", 44)
	checkEqHost(t, "resolved.com:44", "test", 33, "resolved.com", "test", 44)

	// In brackets
	checkEqHost(t, "[resolved]:44", "test", 33, "resolved", "test", 44)

	// URI
	checkEqHost(t, "ssh://user@resolved:44", "test", 33, "resolved", "user", 44)
	if _, _, _, err := ParseHostName("ssh://resolved/path", "test", 33); err == nil {
		t.Errorf("a host with a path is read without an error")
	}
}
