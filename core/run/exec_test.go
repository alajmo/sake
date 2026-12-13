package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/test"
)

func TestWorkDir(t *testing.T) {
	cmd := func(localDir, remoteDir string) dao.TaskCmd {
		return dao.TaskCmd{LocalDir: localDir, RemoteDir: remoteDir, RootDir: "/task-ctx"}
	}
	server := func(localDir, remoteDir string) dao.Server {
		return dao.Server{LocalDir: localDir, RemoteDir: remoteDir, RootDir: "/server-ctx"}
	}

	// Remote: task remote_dir over server remote_dir, never joined.
	test.CheckEqS(t, getWorkDir(false, cmd("", ""), server("", "")), "")
	test.CheckEqS(t, getWorkDir(false, cmd("", ""), server("", "app")), "app")
	test.CheckEqS(t, getWorkDir(false, cmd("", ""), server("", "/opt/app")), "/opt/app")
	test.CheckEqS(t, getWorkDir(false, cmd("", "logs"), server("", "")), "logs")
	test.CheckEqS(t, getWorkDir(false, cmd("", "logs"), server("", "/opt/app")), "logs")
	test.CheckEqS(t, getWorkDir(false, cmd("", "/var/log"), server("", "/opt/app")), "/var/log")

	// Remote ignores local_dir.
	test.CheckEqS(t, getWorkDir(false, cmd("/task-ldir", ""), server("server-ldir", "")), "")

	// Local: task local_dir (already absolute) over server local_dir (relative
	// to the server's config), defaulting to the task's config folder.
	test.CheckEqS(t, getWorkDir(true, cmd("", ""), server("", "")), "/task-ctx")
	test.CheckEqS(t, getWorkDir(true, cmd("", ""), server("build", "")), "/server-ctx/build")
	test.CheckEqS(t, getWorkDir(true, cmd("", ""), server("/tmp", "")), "/tmp")
	test.CheckEqS(t, getWorkDir(true, cmd("/task-ctx/build", ""), server("", "")), "/task-ctx/build")
	test.CheckEqS(t, getWorkDir(true, cmd("/task-ctx/build", ""), server("/tmp", "")), "/task-ctx/build")
	test.CheckEqS(t, getWorkDir(true, cmd("/opt", ""), server("build", "")), "/opt")

	// Local ignores remote_dir.
	test.CheckEqS(t, getWorkDir(true, cmd("", "/var/log"), server("", "/opt/app")), "/task-ctx")
}

func TestRemoteCmdString(t *testing.T) {
	env := []string{"S_NAME=web", "FOO=it's"}

	test.CheckEqS(t, remoteCmdString(nil, "", "", "ls", nil), "ls")
	test.CheckEqS(t, remoteCmdString(nil, "", "bash -c", "echo 'a   b'", nil), `bash -c 'echo '\''a   b'\'''`)
	test.CheckEqS(t, remoteCmdString(env, "", "bash -c", "pwd", nil), `export S_NAME='web';export FOO='it'\''s'; bash -c 'pwd'`)
	test.CheckEqS(t, remoteCmdString(env, "/opt/my app", "bash -c", "pwd", nil), `CDPATH= cd -- '/opt/my app' || exit 1;export S_NAME='web';export FOO='it'\''s'; bash -c 'pwd'`)
	test.CheckEqS(t, remoteCmdString(nil, "logs", "", "pwd", nil), `CDPATH= cd -- 'logs' || exit 1; pwd`)
	test.CheckEqS(t, remoteCmdString(nil, "-dir", "", "pwd", nil), `CDPATH= cd -- '-dir' || exit 1; pwd`)
	test.CheckEqS(t, remoteCmdString(nil, "~", "", "pwd", nil), `CDPATH= cd -- ~ || exit 1; pwd`)
}

func TestQuoteRemoteDir(t *testing.T) {
	test.CheckEqS(t, quoteRemoteDir("~"), `~`)
	test.CheckEqS(t, quoteRemoteDir("~/my app"), `~/'my app'`)
	test.CheckEqS(t, quoteRemoteDir("/opt/app"), `'/opt/app'`)
	test.CheckEqS(t, quoteRemoteDir("it's"), `'it'\''s'`)
	test.CheckEqS(t, quoteRemoteDir("~user/x"), `'~user/x'`)
}

// parseTask runs ParseTask on a task with two commands, with the flags that
// set marks as given on the command line
func parseTask(t *testing.T, task dao.Task, config dao.Config, flags core.RunFlags, set core.SetRunFlags) *dao.Task {
	t.Helper()
	run := Run{Task: &task, Config: config, Canceler: NewCanceler()}
	if err := run.ParseTask(nil, nil, &flags, &set); err != nil {
		t.Fatal(err)
	}
	return run.Task
}

func TestParseTaskTTYFlag(t *testing.T) {
	task := dao.Task{Tasks: []dao.TaskCmd{{Cmd: "a"}, {Cmd: "b"}}}

	parsed := parseTask(t, task, dao.Config{}, core.RunFlags{TTY: true}, core.SetRunFlags{TTY: true})
	for _, cmd := range parsed.Tasks {
		if !cmd.TTY {
			t.Fatalf("--tty didn't set tty on %q", cmd.Cmd)
		}
	}

	task = dao.Task{Tasks: []dao.TaskCmd{{Cmd: "a", TTY: true}}}
	parsed = parseTask(t, task, dao.Config{}, core.RunFlags{}, core.SetRunFlags{})
	if !parsed.Tasks[0].TTY {
		t.Fatal("a command's own tty was dropped without --tty")
	}
}

// --theme replaces the task's own theme only when it's given, though the
// flag defaults to "default"
func TestParseTaskThemeFlag(t *testing.T) {
	own := dao.Theme{Name: "own"}
	config := dao.Config{Themes: []dao.Theme{{Name: "default"}, {Name: "other"}}}
	task := dao.Task{Theme: own, Tasks: []dao.TaskCmd{{Cmd: "a"}}}

	parsed := parseTask(t, task, config, core.RunFlags{Theme: "default"}, core.SetRunFlags{})
	test.CheckEqS(t, parsed.Theme.Name, "own")

	parsed = parseTask(t, task, config, core.RunFlags{Theme: "other"}, core.SetRunFlags{Theme: true})
	test.CheckEqS(t, parsed.Theme.Name, "other")
}

func TestBecomeCmdString(t *testing.T) {
	root := &Become{User: "root", Prompt: "[p]"}
	env := []string{"FOO=it's"}
	// What the login shell runs for sudo's sh: it says it started, reads the
	// env from stdin, and runs the command with /dev/null as stdin
	wrap := func(user, cd, cmd string) string {
		script := `printf %s '[p-start]' >&2; while IFS= read -r __sake_line; do [ "$__sake_line" = sake-env ] && break; done; __sake_env=$(cat); ` + cd + `eval "$__sake_env"; ` +
			`[ "${__sake_env_ok-}" = 1 ] || { echo 'sake: the env of the command did not arrive' >&2; exit 1; }; ` +
			`unset __sake_line __sake_env __sake_env_ok; exec </dev/null; ` + cmd
		return "sudo -S -p '[p]' -u '" + user + "' -H -- sh -c " + shellQuote(script)
	}

	test.CheckEqS(t, remoteCmdString(nil, "", "", "id -un", root), wrap("root", "", "id -un"))
	test.CheckEqS(t, remoteCmdString(nil, "", "bash -c", "echo 'a'", root), wrap("root", "", `bash -c 'echo '\''a'\'''`))
	// The env isn't in the command line, as sudo logs it
	test.CheckEqS(t, remoteCmdString(env, "/opt/app", "", "pwd", &Become{User: "deploy", Prompt: "[p]"}),
		wrap("deploy", `CDPATH= cd -- '/opt/app' || exit 1; `, "pwd"))
	// A user can't be read as an option, and the password is never in the command line
	test.CheckEqS(t, remoteCmdString(nil, "", "", "id", &Become{User: "-s", Prompt: "[p]", Password: "secret"}), wrap("-s", "", "id"))
}

func TestResolveBecomeAndCmdBecome(t *testing.T) {
	yes, no := core.Ptr(true), core.Ptr(false)
	run := &Run{}

	check := func(name string, cmd dao.TaskCmd, task dao.Task, server dao.Server, cfg dao.Config, want *Become) {
		t.Helper()
		run.Config = cfg
		got := run.cmdBecome(&cmd, &task, &server)
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}

	check("off by default", dao.TaskCmd{}, dao.Task{}, dao.Server{}, dao.Config{}, nil)
	check("config", dao.TaskCmd{}, dao.Task{}, dao.Server{}, dao.Config{Become: yes}, &Become{User: "root"})
	check("server user", dao.TaskCmd{}, dao.Task{}, dao.Server{Become: yes, BecomeUser: "deploy"}, dao.Config{}, &Become{User: "deploy"})
	check("config user, server become", dao.TaskCmd{}, dao.Task{}, dao.Server{Become: yes}, dao.Config{BecomeUser: "ops"}, &Become{User: "ops"})
	check("user without become", dao.TaskCmd{}, dao.Task{}, dao.Server{BecomeUser: "deploy"}, dao.Config{}, nil)
	check("task over server", dao.TaskCmd{}, dao.Task{Become: no}, dao.Server{Become: yes}, dao.Config{}, nil)
	check("command over task", dao.TaskCmd{Become: yes, BecomeUser: "a"}, dao.Task{Become: no, BecomeUser: "b"}, dao.Server{}, dao.Config{}, &Become{User: "a"})
	check("command turns off", dao.TaskCmd{Become: no}, dao.Task{Become: yes}, dao.Server{Become: yes}, dao.Config{Become: yes}, nil)
	check("command changes only user", dao.TaskCmd{BecomeUser: "x"}, dao.Task{}, dao.Server{Become: yes}, dao.Config{}, &Become{User: "x"})

	// Local and tty commands run on this machine, and are never become
	check("local cmd", dao.TaskCmd{Local: true}, dao.Task{}, dao.Server{}, dao.Config{Become: yes}, nil)
	check("local server", dao.TaskCmd{}, dao.Task{}, dao.Server{Local: true, Become: yes}, dao.Config{}, nil)
	check("tty", dao.TaskCmd{TTY: true}, dao.Task{}, dao.Server{Become: yes}, dao.Config{}, nil)
}

func TestResolveBecomePasswords(t *testing.T) {
	yes := core.Ptr(true)
	str := core.Ptr[string]
	servers := []dao.Server{
		{Name: "own", Become: yes, BecomePassword: str("own-pw")},
		{Name: "cmd", Become: yes, BecomePassword: str("$(echo from-cmd)")},
		{Name: "plain", Become: yes},
		{Name: "off"},
		{Name: "local", Local: true, Become: yes},
	}
	task := &dao.Task{Tasks: []dao.TaskCmd{{Cmd: "id"}}}

	t.Run("server, then config", func(t *testing.T) {
		run := &Run{Servers: servers, Task: task, Config: dao.Config{BecomePassword: str("$(echo cfg)")}}
		if err := run.ResolveBecomePasswords(&core.RunFlags{}); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"own": "own-pw", "cmd": "from-cmd", "plain": "cfg"}
		if len(run.becomePasswords) != len(want) {
			t.Errorf("got %v, want %v", run.becomePasswords, want)
		}
		for name, pw := range want {
			if run.becomePasswords[name] != pw {
				t.Errorf("%s: got %q, want %q", name, run.becomePasswords[name], pw)
			}
		}
		// It gets to the command, and a server without one has none
		if b := run.cmdBecome(&task.Tasks[0], task, &servers[0]); b == nil || b.Password != "own-pw" {
			t.Errorf("own: %v", b)
		}
	})

	t.Run("none needed", func(t *testing.T) {
		// Nothing asks for a password if no command becomes another user, also
		// with a become_password that can't be evaluated
		run := &Run{Servers: []dao.Server{{Name: "off"}}, Task: task, Config: dao.Config{BecomePassword: str("$(exit 1)"), BecomeAskPass: true}}
		if err := run.ResolveBecomePasswords(&core.RunFlags{}); err != nil || run.becomePasswords != nil {
			t.Errorf("got %v, %v", run.becomePasswords, err)
		}
	})

	t.Run("evaluated once", func(t *testing.T) {
		counter := filepath.Join(t.TempDir(), "count")
		cfg := dao.Config{BecomePassword: str("$(echo x >> " + counter + "; echo pw)")}
		run := &Run{Servers: []dao.Server{{Name: "a", Become: yes}, {Name: "b", Become: yes}}, Task: task, Config: cfg}
		if err := run.ResolveBecomePasswords(&core.RunFlags{}); err != nil {
			t.Fatal(err)
		}
		out, _ := os.ReadFile(counter)
		if strings.Count(string(out), "x") != 1 || run.becomePasswords["a"] != "pw" || run.becomePasswords["b"] != "pw" {
			t.Errorf("evaluated %q times, got %v", out, run.becomePasswords)
		}
	})

	t.Run("shared by the tasks", func(t *testing.T) {
		counter := filepath.Join(t.TempDir(), "count")
		cfg := dao.Config{BecomePassword: str("$(echo x >> " + counter + "; echo pw)")}
		typed := "typed"
		// As if it had been asked for, for an earlier task
		cache := &BecomeCache{asked: &typed}
		for range 2 {
			run := &Run{Servers: servers[2:3], Task: task, Config: cfg, BecomeCache: cache}
			if err := run.ResolveBecomePasswords(&core.RunFlags{}); err != nil || run.becomePasswords["plain"] != "pw" {
				t.Fatalf("config: %v, %v", run.becomePasswords, err)
			}
			run = &Run{Servers: servers[2:3], Task: task, BecomeCache: cache}
			if err := run.ResolveBecomePasswords(&core.RunFlags{BecomeAskPass: true}); err != nil || run.becomePasswords["plain"] != "typed" {
				t.Fatalf("asked: %v, %v", run.becomePasswords, err)
			}
		}
		if out, _ := os.ReadFile(counter); strings.Count(string(out), "x") != 1 {
			t.Errorf("evaluated %q", out)
		}
	})

	t.Run("first line", func(t *testing.T) {
		run := &Run{Servers: servers[2:3], Task: task, Config: dao.Config{BecomePassword: str(`$(printf 'pw\r\nuser: x\n')`)}}
		if err := run.ResolveBecomePasswords(&core.RunFlags{}); err != nil || run.becomePasswords["plain"] != "pw" {
			t.Errorf("got %q, %v", run.becomePasswords, err)
		}
	})

	t.Run("empty", func(t *testing.T) {
		run := &Run{Servers: servers[2:3], Task: task, Config: dao.Config{BecomePassword: str("$(true)")}}
		if err := run.ResolveBecomePasswords(&core.RunFlags{}); err != nil {
			t.Fatal(err)
		}
		if b := run.cmdBecome(&task.Tasks[0], task, &servers[2]); b == nil || !b.Empty {
			t.Errorf("got %v", b)
		}
	})

	t.Run("failing command", func(t *testing.T) {
		run := &Run{Servers: []dao.Server{{Name: "a", Become: yes, BecomePassword: str("$(exit 1)")}}, Task: task}
		if err := run.ResolveBecomePasswords(&core.RunFlags{}); err == nil {
			t.Error("no error")
		}
	})

	t.Run("ask", func(t *testing.T) {
		// become_ask_pass of the config comes after a server's own password, so
		// that's not asked for
		own := &Run{Servers: servers[:1], Task: task, Config: dao.Config{BecomeAskPass: true}}
		if err := own.ResolveBecomePasswords(&core.RunFlags{}); err != nil || own.becomePasswords["own"] != "own-pw" {
			t.Errorf("own: %v, %v", own.becomePasswords, err)
		}

		// --become-ask-pass comes before it: it's on the command line
		own = &Run{Servers: servers[:1], Task: task}
		if err := own.ResolveBecomePasswords(&core.RunFlags{BecomeAskPass: true}); err == nil || !strings.Contains(err.Error(), "terminal") {
			t.Errorf("own with the flag: %v", err)
		}

		// No terminal in tests
		run := &Run{Servers: servers[2:3], Task: task}
		if err := run.ResolveBecomePasswords(&core.RunFlags{BecomeAskPass: true}); err == nil || !strings.Contains(err.Error(), "terminal") {
			t.Errorf("flag: %v", err)
		}
		run = &Run{Servers: servers[2:3], Task: task, Config: dao.Config{BecomeAskPass: true}}
		if err := run.ResolveBecomePasswords(&core.RunFlags{}); err == nil || !strings.Contains(err.Error(), "terminal") {
			t.Errorf("config: %v", err)
		}

		// The TUI owns the terminal: it asks for nothing
		run = &Run{Servers: servers[2:3], Task: task, NoPrompt: true}
		if err := run.ResolveBecomePasswords(&core.RunFlags{BecomeAskPass: true}); err != nil || run.becomePasswords["plain"] != "" {
			t.Errorf("no prompt: %v, %v", run.becomePasswords, err)
		}
		// and the command says so, instead of telling to set what is set
		if b := run.cmdBecome(&task.Tasks[0], task, &servers[2]); b == nil || !b.CantAsk {
			t.Errorf("no prompt: %v", b)
		}

		// With become_ask_pass, the config's password is used when it can't ask
		run = &Run{Servers: servers[2:3], Task: task, NoPrompt: true, Config: dao.Config{BecomeAskPass: true, BecomePassword: str("cfg")}}
		if err := run.ResolveBecomePasswords(&core.RunFlags{}); err != nil {
			t.Fatal(err)
		}
		if b := run.cmdBecome(&task.Tasks[0], task, &servers[2]); b == nil || b.Password != "cfg" || b.CantAsk {
			t.Errorf("no prompt, config password: %v", b)
		}
	})
}
