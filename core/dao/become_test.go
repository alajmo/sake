package dao

import (
	"strings"
	"testing"

	"github.com/alajmo/sake/core"
)

func TestResolveBecome(t *testing.T) {
	yes, no := core.Ptr(true), core.Ptr(false)

	tests := []struct {
		name   string
		levels []BecomeSetting
		become bool
		user   string
	}{
		{"nothing set", nil, false, "root"},
		{"user only", []BecomeSetting{{User: "deploy"}}, false, "deploy"},
		{"first level wins", []BecomeSetting{{Become: yes}, {Become: no}}, true, "root"},
		{"off in an inner level", []BecomeSetting{{Become: no}, {Become: yes, User: "deploy"}}, false, "deploy"},
		{"become and user are separate", []BecomeSetting{{User: "a"}, {Become: yes, User: "b"}}, true, "a"},
		{"skips unset levels", []BecomeSetting{{}, {}, {Become: yes}, {User: "ops"}}, true, "ops"},
	}
	for _, tt := range tests {
		become, user := ResolveBecome(tt.levels...)
		if become != tt.become || user != tt.user {
			t.Errorf("%s: got %v, %q, want %v, %q", tt.name, become, user, tt.become, tt.user)
		}
	}
}

// become and become_user of a task and its references reach the commands, in
// the order of shell: the entry, the task, then the referenced tasks
func TestBecomeIsPassedToCommands(t *testing.T) {
	config, err := parseTestConfig(t, `become: true
become_user: cfg
servers:
  web:
    host: 10.0.0.1
    become: true
    become_user: srv
  db:
    host: 10.0.0.2
tasks:
  plain:
    cmd: id
  own:
    become: true
    become_user: deploy
    cmd: id
  leaf:
    become_user: leaf-user
    cmd: id
  nested:
    become: true
    tasks:
      - task: leaf
  entry:
    tasks:
      - task: leaf
        become: false
        become_user: entry-user
      - cmd: id
        become: true
  deep:
    become: true
    become_user: root-user
    tasks:
      - task: nested
`)
	if err != nil {
		t.Fatal(err)
	}

	if config.Become == nil || !*config.Become || config.BecomeUser != "cfg" {
		t.Errorf("config: %v, %q", config.Become, config.BecomeUser)
	}
	if s := config.Servers[0]; s.Become == nil || !*s.Become || s.BecomeUser != "srv" {
		t.Errorf("server web: %v, %q", s.Become, s.BecomeUser)
	}
	if s := config.Servers[1]; s.Become != nil || s.BecomeUser != "" {
		t.Errorf("server db: %v, %q", s.Become, s.BecomeUser)
	}

	str := func(b *bool) string {
		if b == nil {
			return "unset"
		}
		if *b {
			return "true"
		}
		return "false"
	}
	tests := []struct {
		task   string
		become string
		user   string
	}{
		{"plain", "unset", ""},
		{"own", "true", "deploy"},
		{"nested", "true", "leaf-user"},
		{"deep", "true", "root-user"},
	}
	for _, tt := range tests {
		cmd := commandOf(t, config, tt.task)
		if str(cmd.Become) != tt.become || cmd.BecomeUser != tt.user {
			t.Errorf("%s: %s, %q, want %s, %q", tt.task, str(cmd.Become), cmd.BecomeUser, tt.become, tt.user)
		}
	}

	for _, task := range config.Tasks {
		if task.ID != "entry" {
			continue
		}
		if len(task.Tasks) != 2 {
			t.Fatalf("entry has %d commands", len(task.Tasks))
		}
		if c := task.Tasks[0]; str(c.Become) != "false" || c.BecomeUser != "entry-user" {
			t.Errorf("entry's task entry: %s, %q", str(c.Become), c.BecomeUser)
		}
		if c := task.Tasks[1]; str(c.Become) != "true" || c.BecomeUser != "" {
			t.Errorf("entry's cmd entry: %s, %q", str(c.Become), c.BecomeUser)
		}
	}
}

func TestBecomeOnLocalIsAnError(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{"local server", "servers:\n  here:\n    local: true\n    become: true\n"},
		{"local task", "tasks:\n  t:\n    local: true\n    become: true\n    cmd: id\n"},
		{"tty task", "tasks:\n  t:\n    tty: true\n    become: true\n    cmd: id\n"},
		{"local command", "tasks:\n  t:\n    tasks:\n      - cmd: id\n        local: true\n        become: true\n"},
		{"command of a local task", "tasks:\n  t:\n    local: true\n    tasks:\n      - cmd: id\n        become: true\n"},
		{"command of a tty task", "tasks:\n  t:\n    tty: true\n    tasks:\n      - cmd: id\n        become: true\n"},
	}
	for _, tt := range tests {
		_, err := parseTestConfig(t, tt.yaml)
		if err == nil || !strings.Contains(err.Error(), "become cannot be used") {
			t.Errorf("%s: error %v", tt.name, err)
		}
	}

	// Off is fine, and so is a local server under a config that becomes
	_, err := parseTestConfig(t, "become: true\nservers:\n  here:\n    local: true\n    become: false\ntasks:\n  t:\n    local: true\n    become: false\n    cmd: id\n")
	if err != nil {
		t.Errorf("become: false on local: %v", err)
	}
	_, err = parseTestConfig(t, "become: true\nservers:\n  here:\n    local: true\ntasks:\n  t:\n    local: true\n    cmd: id\n")
	if err != nil && strings.Contains(err.Error(), "become") {
		t.Errorf("inherited become on local: %v", err)
	}
}

func TestBecomePasswordIsParsed(t *testing.T) {
	config, err := parseTestConfig(t, `become_password: $(pass sudo)
become_ask_pass: true
servers:
  web:
    host: 10.0.0.1
    become_password: secret
  db:
    host: 10.0.0.2
tasks:
  t:
    cmd: id
`)
	if err != nil {
		t.Fatal(err)
	}

	if config.BecomePassword == nil || *config.BecomePassword != "$(pass sudo)" || !config.BecomeAskPass {
		t.Errorf("config: %v, %v", config.BecomePassword, config.BecomeAskPass)
	}
	if s := config.Servers[0]; s.BecomePassword == nil || *s.BecomePassword != "secret" {
		t.Errorf("web: %v", s.BecomePassword)
	}
	if s := config.Servers[1]; s.BecomePassword != nil {
		t.Errorf("db: %v", *s.BecomePassword)
	}
}

// A command that's not local, though its task is, can become another user, and
// so can a reference, which takes local from the task it references
func TestBecomeOnRemoteCommandOfLocalTask(t *testing.T) {
	_, err := parseTestConfig(t, `tasks:
  base:
    cmd: id
  t:
    local: true
    tasks:
      - cmd: id
        local: false
        become: true
      - task: base
        become: true
`)
	if err != nil {
		t.Fatal(err)
	}
}
