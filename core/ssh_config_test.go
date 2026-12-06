package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// IdentityAgent returns the IdentityAgent ssh uses for host, the host as
// written
func (c *SSHConfig) IdentityAgent(host string) string {
	return c.IdentityAgentFor(SSHTarget{Host: host})
}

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

// IdentityAgent is read as ssh reads it: the first value of the sections that
// match, in the file's order
func TestSSHConfigIdentityAgentLikeSSH(t *testing.T) {
	tests := []struct {
		name    string
		content string
		host    string
		want    string
	}{
		{"an earlier wildcard wins", "Host *.lab\n  IdentityAgent /a.sock\n\nHost *\n  IdentityAgent /b.sock\n", "vm.lab", "/a.sock"},
		{"an earlier Host * wins over the host's own", "Host *\n  IdentityAgent /b.sock\n\nHost own\n  IdentityAgent none\n", "own", "/b.sock"},
		{"before any Host", "IdentityAgent /top.sock\nHost own\n  IdentityAgent /own.sock\n", "own", "/top.sock"},
		{"the first value of a section", "Host a\n  IdentityAgent /1.sock\n  IdentityAgent /2.sock\n", "a", "/1.sock"},
		{"a Match block doesn't apply", "Host a\n  User root\nMatch exec \"test -S /1p.sock\"\n  IdentityAgent /1p.sock\n", "a", ""},
		{"a Match block doesn't apply to the implicit Host *", "Match exec \"test -S /1p.sock\"\n  IdentityAgent /1p.sock\nHost *\n  IdentityAgent /b.sock\n", "a", "/b.sock"},
		{"Match all applies", "Match all\n  IdentityAgent /all.sock\n", "a", "/all.sock"},
		{"? is one character", "Host web?\n  IdentityAgent /q.sock\n", "web1", "/q.sock"},
		{"? isn't two characters", "Host web?\n  IdentityAgent /q.sock\n", "web12", ""},
		{"a negated pattern", "Host *.lab !bad.lab\n  IdentityAgent /a.sock\n", "bad.lab", ""},
		{"a pattern next to a negated one", "Host *.lab !bad.lab\n  IdentityAgent /a.sock\n", "good.lab", "/a.sock"},
		{"case is ignored", "Host Web.LAB\n  IdentityAgent /a.sock\n", "web.lab", "/a.sock"},
		{"= between keyword and value", "Host a\n  IdentityAgent=/eq.sock\n", "a", "/eq.sock"},
		{"= with blanks", "Host a\n  IdentityAgent = \"/my agent.sock\"\n", "a", "/my agent.sock"},
		{"a tab", "Host a\n\tIdentityAgent\t/tab.sock\n", "a", "/tab.sock"},
		{"several patterns", "Host a b\n  IdentityAgent /ab.sock\n", "b", "/ab.sock"},
	}
	for _, tt := range tests {
		config, err := parseSSHConfig(strings.NewReader(tt.content), "config")
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		if got := config.IdentityAgent(tt.host); got != tt.want {
			t.Errorf("%s: IdentityAgent(%q) = %q, want %q", tt.name, tt.host, got, tt.want)
		}
	}
}

// An included file's sections apply in its place, only where the section
// that includes it does. A relative path is in ~/.ssh, and it can be a glob.
func TestSSHConfigIdentityAgentInclude(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".ssh", "conf.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(home, ".ssh", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("conf.d/1password", "Host other\n  IdentityAgent /1p.sock\n")
	write("lab", "IdentityAgent /lab.sock\n")

	// As indentation means nothing, an Include after a Host line is in that
	// section, so the global one comes first
	content := "Include conf.d/*\n\nHost *.lab\n  Include ~/.ssh/lab\n\nHost *\n  IdentityAgent /b.sock\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{"vm.lab": "/lab.sock", "other": "/1p.sock", "elsewhere": "/b.sock"} {
		if got := config.IdentityAgent(host); got != want {
			t.Errorf("IdentityAgent(%q) = %q, want %q", host, got, want)
		}
	}
}

// What the IdentityAgent reader can't read is skipped, and the parse goes on,
// as a config that sake read before must still be read
func TestSSHConfigIdentityAgentSkipsUnreadable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// A glob that matches a directory, and a file that includes itself
	if err := os.MkdirAll(filepath.Join(home, ".ssh", "conf.d", "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	loop := filepath.Join(home, ".ssh", "conf.d", "loop")
	if err := os.WriteFile(loop, []byte("Include conf.d/lo*\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	content := "Include conf.d/*\nHost a\n  Comment " + strings.Repeat("x", 100_000) + "\n\nHost *\n  IdentityAgent /b.sock\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	if got := config.IdentityAgent("a"); got != "/b.sock" {
		t.Errorf("IdentityAgent(%q) = %q, want %q", "a", got, "/b.sock")
	}
}

// ssh allows = between a keyword and its value, with or without blanks, and
// tabs
func TestSSHConfigKeyValue(t *testing.T) {
	content := "Host a\n  User=root\n  Port = 2222\n  HostName\t10.0.0.1\n  IdentityFile= ~/.ssh/a\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	a := config.Hosts["a"]
	if a.User != "root" || a.Port != "2222" || a.HostName != "10.0.0.1" || len(a.IdentityFiles) != 1 || a.IdentityFiles[0] != "~/.ssh/a" {
		t.Errorf("host a is %+v, want user root, port 2222, host name 10.0.0.1 and identity file ~/.ssh/a", a)
	}
}

// A Match block's settings don't join the section before it: Match all
// applies to every host, and the others, whose criteria aren't evaluated,
// to none
func TestSSHConfigMatchBlocks(t *testing.T) {
	content := "Host a\n  HostName 10.0.0.1\nMatch exec \"test -S /1p.sock\"\n  User deploy\n  Port 2200\nMatch all\n  Port 2222\nHost b\n  HostName 10.0.0.2\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		host := config.Hosts[name]
		if host.User != "" || host.Port != "2222" {
			t.Errorf("host %s has user %q and port %q, want no user, from the Match exec block, and port 2222, from Match all", name, host.User, host.Port)
		}
	}
	if _, ok := config.Hosts[skippedMatchBlock]; ok {
		t.Error("a skipped Match block is a host")
	}
}

// An Include is read as ssh reads it: a relative path from ~/.ssh, globs, and
// what can't be read or parsed is skipped
func TestSSHConfigInclude(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(filepath.Join(dir, "conf.d", "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"work":           "Host work\n  HostName 10.0.0.1\n  User deploy\n",
		"conf.d/lab":     "Host lab\n  HostName 10.0.0.2\n",
		"conf.d/invalid": "Host broken\n  ForwardAgent\n",
		"conf.d/self":    "Include conf.d/self\nHost self\n  HostName 10.0.0.3\n",
		"match":          "Host matched\n  HostName 10.0.0.4\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	content := "Include work\nInclude conf.d/*\nMatch exec \"false\"\n  Include match\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	for name, hostName := range map[string]string{"work": "10.0.0.1", "lab": "10.0.0.2", "self": "10.0.0.3"} {
		if got := config.Hosts[name].HostName; got != hostName {
			t.Errorf("host %s has HostName %q, want %q", name, got, hostName)
		}
	}
	if config.Hosts["work"].User != "deploy" {
		t.Errorf("host work has user %q, want deploy", config.Hosts["work"].User)
	}
	if _, ok := config.Hosts["matched"]; ok {
		t.Error("an Include under a Match block that doesn't apply is read")
	}
}

// Includes that include each other end, where reading every path to depth 16
// would take billions of reads
func TestSSHConfigIncludeLoop(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".ssh", "conf.d")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		content := "Include conf.d/*\nHost " + name + "\n  IdentityAgent /" + name + ".sock\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	done := make(chan *SSHConfig, 1)
	go func() {
		config, err := parseSSHConfig(strings.NewReader("Include conf.d/*\n"), "config")
		if err != nil {
			t.Error(err)
		}
		done <- config
	}()
	select {
	case config := <-done:
		if config != nil && config.IdentityAgent("d") != "/d.sock" {
			t.Errorf("IdentityAgent(d) = %q, want /d.sock", config.IdentityAgent("d"))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an Include loop doesn't end")
	}
}

// A relative Include of a system config is in /etc/ssh, of a user's config in
// ~/.ssh
func TestIncludeBaseDir(t *testing.T) {
	t.Setenv("HOME", "/home/test")
	for path, want := range map[string]string{
		"/etc/ssh/ssh_config":    "/etc/ssh",
		"/home/test/.ssh/config": "/home/test/.ssh",
		"/srv/sake/ssh_config":   "/home/test/.ssh",
	} {
		if got := newIncludes(path).baseDir; got != want {
			t.Errorf("a relative Include of %s is in %q, want %q", path, got, want)
		}
	}
}

// A trailing comment on a line isn't read as arguments
func TestSSHConfigTrailingComment(t *testing.T) {
	content := "Host bastion # prod jump\n  IdentityAgent /1p.sock # the 1Password agent\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{"bastion": "/1p.sock", "prod": "", "jump": "", "#": ""} {
		if got := config.IdentityAgent(host); got != want {
			t.Errorf("IdentityAgent(%q) = %q, want %q", host, got, want)
		}
	}
	if got := configFields(`a#b "c # d" e`); !slices.Equal(got, []string{"a#b", "c # d", "e"}) {
		t.Errorf("configFields gives %q, want a # inside an argument or quotes kept", got)
	}
}

// A Match block whose criteria are host, originalhost, user or localuser is
// evaluated, as in ssh
func TestSSHConfigIdentityAgentMatch(t *testing.T) {
	content := `
Match host *.work,!db.work
  IdentityAgent /work.sock
Match originalhost lab* user deploy
  IdentityAgent /lab.sock
Match !user root
  IdentityAgent /notroot.sock
Match exec "true" host *.exec
  IdentityAgent /exec.sock
Host *
  IdentityAgent /b.sock
`
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		target SSHTarget
		want   string
	}{
		// Match host matches the HostName, not the host as written
		{SSHTarget{Host: "alias", HostName: "vm.work", User: "root"}, "/work.sock"},
		{SSHTarget{Host: "vm.work", HostName: "10.0.0.1", User: "root"}, "/b.sock"},
		{SSHTarget{Host: "db.work", User: "root"}, "/b.sock"},
		// Match originalhost matches the host as written, and every
		// criterion must hold
		{SSHTarget{Host: "lab1", HostName: "10.0.0.2", User: "deploy"}, "/lab.sock"},
		{SSHTarget{Host: "lab1", HostName: "10.0.0.2", User: "root"}, "/b.sock"},
		// A negated criterion
		{SSHTarget{Host: "other", User: "admin"}, "/notroot.sock"},
		// A block with a criterion that isn't evaluated never applies
		{SSHTarget{Host: "vm.exec", User: "root"}, "/b.sock"},
	}
	for _, tt := range tests {
		if got := config.IdentityAgentFor(tt.target); got != tt.want {
			t.Errorf("IdentityAgentFor(%+v) = %q, want %q", tt.target, got, tt.want)
		}
	}
}

// A quoted value is read without its quotes, and a trailing comment isn't
// part of a value, as in ssh
func TestSSHConfigQuotedValues(t *testing.T) {
	content := "Host a\n  IdentityFile \"~/.ssh/my key\"\n  User \"root\" # admin\n  HostName 10.0.0.1 # lab\n  Port 2222\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	a := config.Hosts["a"]
	if !slices.Equal(a.IdentityFiles, []string{"~/.ssh/my key"}) || a.User != "root" || a.HostName != "10.0.0.1" || a.Port != "2222" {
		t.Errorf("host a is %+v, want the identity file ~/.ssh/my key, user root and host name 10.0.0.1", a)
	}
}

// Host patterns are matched as ssh matches them: ? is one character, a
// negated pattern excludes a host, and case is ignored
func TestSSHConfigHostPatterns(t *testing.T) {
	content := `
Host web1
  Port 2201
Host bad.lab
  Port 2202
Host good.lab
  Port 2203
Host MyHost
  Port 2204
Host web2 !web2
  Port 2205
Host web?
  User deploy
Host *.lab !bad.lab
  User lab
Host myhost
  User mine
`
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]Endpoint{
		"web1":     {Port: "2201", User: "deploy"},
		"good.lab": {Port: "2203", User: "lab"},
		"bad.lab":  {Port: "2202"},
		"MYHOST":   {Port: "2204", User: "mine"},
	} {
		if got := config.Host(name); got.Port != want.Port || got.User != want.User {
			t.Errorf("host %s has port %q and user %q, want %q and %q", name, got.Port, got.User, want.Port, want.User)
		}
	}
	for _, name := range []string{"web?", "!bad.lab", "web2"} {
		if _, ok := config.Hosts[name]; ok {
			t.Errorf("%s is a host of its own", name)
		}
	}
}

// A comment after Match all doesn't make it another block
func TestSSHConfigMatchAllComment(t *testing.T) {
	config, err := parseSSHConfig(strings.NewReader("Match all # everyone\n  User admin\n\nHost a\n  HostName 10.0.0.1\n"), "config")
	if err != nil {
		t.Fatal(err)
	}
	if got := config.Host("a").User; got != "admin" {
		t.Errorf("host a has user %q, want admin from Match all", got)
	}
}

// A host without a Host section of its own gets the settings of the wildcard
// sections that match it from Resolve, as ssh gives them, where Host only has
// the hosts with a section
func TestSSHConfigResolve(t *testing.T) {
	content := "Host *\n  User admin\n  IdentityFile ~/.ssh/corp\nHost *.lab !bad.lab\n  Port 2222\nHost app\n  HostName 10.0.0.1\n  User deploy\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}

	bare := config.Resolve("10.0.0.3")
	if bare.User != "admin" || bare.HostName != "10.0.0.3" || !slices.Equal(bare.IdentityFiles, []string{"~/.ssh/corp"}) || bare.Port != "" {
		t.Errorf("a host without a section is %+v, want the user admin and identity file of Host *", bare)
	}
	if got := config.Resolve("vm.lab"); got.Port != "2222" || got.User != "admin" {
		t.Errorf("vm.lab is %+v, want port 2222 and user admin", got)
	}
	if got := config.Resolve("bad.lab"); got.Port != "" {
		t.Errorf("bad.lab has port %q, want none", got.Port)
	}
	if got := config.Resolve("APP"); got.User != "deploy" || got.HostName != "10.0.0.1" {
		t.Errorf("app is %+v, want its own section", got)
	}
	if got := config.Host("10.0.0.3"); got.User != "" {
		t.Errorf("Host gives %+v for a host without a section, want none", got)
	}
}

// A host's own IdentityFile comes before the one of Host *, as in ssh, where
// sake uses the first
func TestSSHConfigIdentityFileOrder(t *testing.T) {
	content := "Host web\n  HostName 10.0.0.1\n  IdentityFile /own\n\nHost *\n  IdentityFile /wild\n"
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	if got := config.Host("web").IdentityFiles; !slices.Equal(got, []string{"/own", "/wild"}) {
		t.Errorf("web has identity files %q, want /own before /wild", got)
	}
	if got := config.Resolve("other").IdentityFiles; !slices.Equal(got, []string{"/wild"}) {
		t.Errorf("a host without a section has identity files %q, want /wild", got)
	}
}

// ProxyJump and ProxyCommand compete, as in ssh: whichever is set first
// prevents the other, in a section and between a host and Host *
func TestSSHConfigProxyJumpCommandCompete(t *testing.T) {
	content := `
Host jumped
  HostName 10.0.0.1
  ProxyJump jump
Host commanded
  HostName 10.0.0.2
  ProxyCommand nc %h %p
Host both-jump-first
  HostName 10.0.0.3
  ProxyJump jump
  ProxyCommand nc %h %p
Host both-command-first
  HostName 10.0.0.4
  ProxyCommand nc %h %p
  ProxyJump jump
Host nojump
  HostName 10.0.0.5
  ProxyJump none
Host plain
  HostName 10.0.0.6
Host *
  ProxyCommand ssh -W %h:%p wild
`
	config, err := parseSSHConfig(strings.NewReader(content), "config")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][2]string{
		// ProxyJump, ProxyCommand
		"jumped":             {"jump", ""},
		"commanded":          {"", "nc %h %p"},
		"both-jump-first":    {"jump", ""},
		"both-command-first": {"", "nc %h %p"},
		"nojump":             {"none", ""},
		"plain":              {"", "ssh -W %h:%p wild"},
	} {
		if got := config.Host(name); got.ProxyJump != want[0] || got.ProxyCommand != want[1] {
			t.Errorf("%s has ProxyJump %q and ProxyCommand %q, want %q and %q", name, got.ProxyJump, got.ProxyCommand, want[0], want[1])
		}
	}
}
