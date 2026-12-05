package dao

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// commandOf returns the first command of the task with id
func commandOf(t *testing.T, config Config, id string) TaskCmd {
	t.Helper()
	for _, task := range config.Tasks {
		if task.ID == id {
			if len(task.Tasks) == 0 {
				t.Fatalf("task %s has no commands", id)
			}
			return task.Tasks[0]
		}
	}
	t.Fatalf("no task %s", id)
	return TaskCmd{}
}

// A task's values come before those of the tasks it references, however
// deep, and a task list entry's before its task's
func TestNestedReferencePrecedence(t *testing.T) {
	config, err := parseTestConfig(t, `tasks:
  w:
    ldir: /usr
    rdir: /usr
    shell: w-sh
    env: {V: w, W: w}
    cmd: pwd

  n:
    ldir: /sys
    rdir: /sys
    shell: n-sh
    env: {V: n, N: n}
    tasks:
      - task: w

  n-entry:
    ldir: /sys
    tasks:
      - task: w
        ldir: /var

  n2:
    tasks:
      - task: n

  root-direct:
    ldir: /home
    rdir: /home
    shell: root-sh
    env: {V: root}
    tasks:
      - task: w

  root-nested:
    ldir: /home
    rdir: /home
    shell: root-sh
    env: {V: root}
    tasks:
      - task: n

  root-deeper:
    ldir: /home
    tasks:
      - task: n2

  root-entry:
    ldir: /home
    tasks:
      - task: n
        ldir: /opt
        env: {V: entry}

  bare-nested:
    tasks:
      - task: n

  bare-entry:
    tasks:
      - task: n-entry

  root-n-entry:
    ldir: /home
    tasks:
      - task: n-entry
`)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		task      string
		localDir  string
		remoteDir string
		shell     string
		envs      []string
	}{
		{"root-direct", "/home", "/home", "root-sh", []string{"V=root", "W=w"}},
		{"root-nested", "/home", "/home", "root-sh", []string{"V=root", "N=n", "W=w"}},
		{"root-deeper", "/home", "/sys", "n-sh", []string{"V=n", "N=n", "W=w"}},
		{"root-entry", "/opt", "/sys", "n-sh", []string{"V=entry", "N=n", "W=w"}},
		{"bare-nested", "/sys", "/sys", "n-sh", []string{"V=n", "N=n", "W=w"}},
		{"bare-entry", "/var", "/usr", "w-sh", []string{"V=w", "W=w"}},
		{"root-n-entry", "/home", "/usr", "w-sh", []string{"V=w", "W=w"}},
	}
	for _, tt := range tests {
		cmd := commandOf(t, config, tt.task)
		if cmd.LocalDir != tt.localDir || cmd.RemoteDir != tt.remoteDir || cmd.Shell != tt.shell {
			t.Errorf("%s: local_dir %q, remote_dir %q, shell %q, want %q, %q, %q",
				tt.task, cmd.LocalDir, cmd.RemoteDir, cmd.Shell, tt.localDir, tt.remoteDir, tt.shell)
		}
		for _, env := range tt.envs {
			if !slices.Contains(cmd.Envs, env) {
				t.Errorf("%s: env is %q, want it to have %s", tt.task, cmd.Envs, env)
			}
		}
	}
}

// A command of a task from an imported config defaults to that config's
// folder, also through a task in between
func TestImportedTaskDefaultsToItsFolder(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sub, "other.yaml"), `tasks:
  pwd:
    cmd: pwd
  list:
    tasks:
      - cmd: pwd
`)
	root := filepath.Join(dir, "sake.yaml")
	content := `import:
  - sub/other.yaml
tasks:
  ref:
    tasks:
      - task: pwd
  ref-list:
    tasks:
      - task: list
  own:
    tasks:
      - cmd: pwd
`
	writeFile(t, root, content)

	c := ConfigYAML{Path: root, Dir: dir}
	if err := yaml.Unmarshal([]byte(content), &c); err != nil {
		t.Fatal(err)
	}
	config, err := c.parseConfig()
	if err != nil {
		t.Fatal(err)
	}

	for task, want := range map[string]string{"ref": sub, "ref-list": sub, "own": dir} {
		if got := commandOf(t, config, task).RootDir; got != want {
			t.Errorf("%s: the command defaults to %q, want %q", task, got, want)
		}
	}
}
