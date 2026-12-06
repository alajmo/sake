package run

import (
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
	root := &Become{User: "root"}
	env := []string{"FOO=it's"}

	test.CheckEqS(t, remoteCmdString(nil, "", "", "id -un", root), `sudo -n -u 'root' -H -- sh -c 'id -un'`)
	test.CheckEqS(t, remoteCmdString(nil, "", "bash -c", "echo 'a'", root), `sudo -n -u 'root' -H -- sh -c 'bash -c '\''echo '\''\'\'''\''a'\''\'\'''\'''\'''`)
	test.CheckEqS(t, remoteCmdString(env, "/opt/app", "", "pwd", &Become{User: "deploy"}), `sudo -n -u 'deploy' -H -- sh -c 'CDPATH= cd -- '\''/opt/app'\'' || exit 1;export FOO='\''it'\''\'\'''\''s'\''; pwd'`)
	// A user can't be read as an option
	test.CheckEqS(t, remoteCmdString(nil, "", "", "id", &Become{User: "-s"}), `sudo -n -u '-s' -H -- sh -c 'id'`)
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
