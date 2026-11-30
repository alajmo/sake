package dao

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/alajmo/sake/core"
)

func parseDirsYAML(t *testing.T, data string) (string, string, []error) {
	t.Helper()
	var task TaskYAML
	if err := yaml.Unmarshal([]byte(data), &task); err != nil {
		t.Fatalf("%q", err)
	}
	return task.ParseDirs("test")
}

func TestParseDirs(t *testing.T) {
	tests := []struct {
		name      string
		data      string
		localDir  string
		remoteDir string
	}{
		{"unset", "cmd: pwd", "", ""},
		{"full keys", "local_dir: ./build\nremote_dir: /opt/app", "./build", "/opt/app"},
		{"aliases", "ldir: ./build\nrdir: /opt/app", "./build", "/opt/app"},
		{"mixed", "local_dir: ./build\nrdir: /opt/app", "./build", "/opt/app"},
		{"bare tilde", "ldir: ~\nrdir: ~", "~", "~"},
		{"quoted tilde", "ldir: \"~\"\nremote_dir: '~/app'", "~", "~/app"},
		{"null and empty", "ldir: null\nrdir:", "", ""},
		{"number", "rdir: 2024", "", "2024"},
		{"yaml alias", "desc: &app /opt/app\nrdir: *app", "", "/opt/app"},
		{"explicitly tagged null", "rdir: !!null ~", "", ""},
		{"merge key overridden with same spelling", "<<: {rdir: /opt/app}\nrdir: /srv", "", "/srv"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			localDir, remoteDir, errs := parseDirsYAML(t, tt.data)
			if len(errs) > 0 {
				t.Fatalf("unexpected errors: %v", errs)
			}
			if localDir != tt.localDir || remoteDir != tt.remoteDir {
				t.Fatalf("got (%q, %q), want (%q, %q)", localDir, remoteDir, tt.localDir, tt.remoteDir)
			}
		})
	}
}

func TestParseDirsErrors(t *testing.T) {
	var workDirRemoved *core.WorkDirRemoved
	var aliasMultipleDef *core.DirAliasMultipleDef
	var dirNotString *core.DirNotString

	tests := []struct {
		name string
		data string
		want any
	}{
		{"work_dir", "work_dir: /opt", &workDirRemoved},
		{"work_dir empty", `work_dir: ""`, &workDirRemoved},
		{"work_dir null", "work_dir:", &workDirRemoved},
		{"local_dir and ldir", "local_dir: a\nldir: b", &aliasMultipleDef},
		{"remote_dir and rdir", "remote_dir: a\nrdir: b", &aliasMultipleDef},
		{"ldir and local_dir as bare tilde", "ldir: ~\nlocal_dir: /opt", &aliasMultipleDef},
		{"empty local_dir and ldir", "local_dir: \"\"\nldir: /opt", &aliasMultipleDef},
		{"null rdir and remote_dir", "rdir:\nremote_dir: /opt", &aliasMultipleDef},
		{"alias from merge key", "<<: {rdir: /opt/app}\nremote_dir: /srv", &aliasMultipleDef},
		{"list", "rdir: [a, b]", &dirNotString},
		{"map", "local_dir: {a: b}", &dirNotString},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, errs := parseDirsYAML(t, tt.data)
			if len(errs) != 1 {
				t.Fatalf("got %d errors (%v), want 1", len(errs), errs)
			}
			if !errors.As(errs[0], tt.want) {
				t.Fatalf("got error %T, want %T", errs[0], tt.want)
			}
		})
	}
}

func TestParseDirsServerAndTaskRef(t *testing.T) {
	var server ServerYAML
	if err := yaml.Unmarshal([]byte("host: a\nrdir: /srv\nldir: out"), &server); err != nil {
		t.Fatalf("%q", err)
	}
	localDir, remoteDir, errs := server.ParseDirs("server")
	if len(errs) > 0 || localDir != "out" || remoteDir != "/srv" {
		t.Fatalf("server: got (%q, %q, %v)", localDir, remoteDir, errs)
	}

	var ref TaskRefYAML
	if err := yaml.Unmarshal([]byte("cmd: pwd\nwork_dir: /tmp"), &ref); err != nil {
		t.Fatalf("%q", err)
	}
	if _, _, errs := ref.ParseDirs("task"); len(errs) != 1 {
		t.Fatalf("task ref: want work_dir error, got %v", errs)
	}
}

func TestResolveLocalDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}

	tests := []struct {
		dir  string
		want string
	}{
		{"", ""},
		{"build", "/project/build"},
		{"./build/../out", "/project/out"},
		{"/opt/app/", "/opt/app"},
		{"~", home},
		{"~/code", filepath.Join(home, "code")},
	}

	for _, tt := range tests {
		if got := ResolveLocalDir(tt.dir, "/project"); got != tt.want {
			t.Errorf("ResolveLocalDir(%q) = %q, want %q", tt.dir, got, tt.want)
		}
	}
}

func TestResolveLocalDirWithoutHOME(t *testing.T) {
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		t.Skip("no user database entry")
	}

	// Falls back to the user database when $HOME is unset
	t.Setenv("HOME", "")
	if got, want := ResolveLocalDir("~/code", "/project"), filepath.Join(u.HomeDir, "code"); got != want {
		t.Errorf("ResolveLocalDir(~/code) = %q, want %q", got, want)
	}
}
