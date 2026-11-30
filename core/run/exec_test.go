package run

import (
	"testing"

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

	test.CheckEqS(t, remoteCmdString(nil, "", "", "ls"), "ls")
	test.CheckEqS(t, remoteCmdString(nil, "", "bash -c", "echo 'a   b'"), `bash -c 'echo '\''a   b'\'''`)
	test.CheckEqS(t, remoteCmdString(env, "", "bash -c", "pwd"), `export S_NAME='web';export FOO='it'\''s'; bash -c 'pwd'`)
	test.CheckEqS(t, remoteCmdString(env, "/opt/my app", "bash -c", "pwd"), `CDPATH= cd -- '/opt/my app' || exit 1;export S_NAME='web';export FOO='it'\''s'; bash -c 'pwd'`)
	test.CheckEqS(t, remoteCmdString(nil, "logs", "", "pwd"), `CDPATH= cd -- 'logs' || exit 1; pwd`)
	test.CheckEqS(t, remoteCmdString(nil, "-dir", "", "pwd"), `CDPATH= cd -- '-dir' || exit 1; pwd`)
	test.CheckEqS(t, remoteCmdString(nil, "~", "", "pwd"), `CDPATH= cd -- ~ || exit 1; pwd`)
}

func TestQuoteRemoteDir(t *testing.T) {
	test.CheckEqS(t, quoteRemoteDir("~"), `~`)
	test.CheckEqS(t, quoteRemoteDir("~/my app"), `~/'my app'`)
	test.CheckEqS(t, quoteRemoteDir("/opt/app"), `'/opt/app'`)
	test.CheckEqS(t, quoteRemoteDir("it's"), `'it'\''s'`)
	test.CheckEqS(t, quoteRemoteDir("~user/x"), `'~user/x'`)
}
