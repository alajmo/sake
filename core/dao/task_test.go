package dao

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A task with a parse error is left out of the task list. Errors found later
// for the tasks after it (here a missing theme and spec) must still point at
// those tasks, also across imported configs.
func TestTaskErrorsPointAtTheirTask(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sake.yaml")
	other := filepath.Join(dir, "other.yaml")

	writeFile(t, root, `import:
  - other.yaml
tasks:
  bad1:
    work_dir: /tmp
    cmd: pwd
  bad2:
    theme: nonexistent
    cmd: pwd
`)
	writeFile(t, other, `tasks:
  bad3:
    work_dir: /tmp
    cmd: pwd
  bad4:
    spec: nonexistent
    cmd: pwd
`)

	c := ConfigYAML{Path: root, Dir: dir}
	if err := yaml.Unmarshal([]byte(readFile(t, root)), &c); err != nil {
		t.Fatal(err)
	}

	_, err := c.parseConfig()
	if err == nil {
		t.Fatal("parseConfig() returned no error")
	}
	msg := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(err.Error(), "")

	tests := []struct {
		err  string
		want string
	}{
		{"theme", root + ":7"},
		{"spec", other + ":5"},
	}
	for _, tt := range tests {
		got := locationOf(msg, tt.err)
		if got != tt.want {
			t.Errorf("%s error points at %q, want %q\nerrors:\n%s", tt.err, got, tt.want, msg)
		}
	}
}

// locationOf returns the location printed under the first error that mentions
// both kind and `nonexistent`.
func locationOf(msg string, kind string) string {
	lines := strings.Split(msg, "\n")
	for i, line := range lines {
		if strings.Contains(line, kind) && strings.Contains(line, "`nonexistent`") && i+1 < len(lines) {
			return strings.TrimPrefix(strings.TrimSpace(lines[i+1]), "--> ")
		}
	}
	return ""
}

func writeFile(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
