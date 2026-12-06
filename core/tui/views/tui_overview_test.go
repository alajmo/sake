package views

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/alajmo/sake/core/dao"
)

func TestPaneTitle(t *testing.T) {
	for _, c := range []struct {
		name         string
		shown, total int
		want         string
	}{
		{"[1] Servers", 10, 10, "[1] Servers (10)"},
		{"Tags", 3, 10, "Tags (3/10)"},
		{"Tasks", 0, 4, "Tasks (0/4)"},
		{"Tasks", 0, 0, "Tasks (0)"},
		{"", 3, 10, ""},
	} {
		if got := paneTitle(c.name, c.shown, c.total); got != c.want {
			t.Errorf("paneTitle(%q, %d, %d) = %q, want %q", c.name, c.shown, c.total, got, c.want)
		}
	}
}

func TestOverviewSections(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	userConfigDir := filepath.Join(home, ".config", "sake")
	configDir := filepath.Join(home, "work")
	for _, d := range []string{userConfigDir, filepath.Join(configDir, "shared"), filepath.Join(home, ".ssh")} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	files := map[string]string{
		filepath.Join(configDir, "sake.yaml"): `import:
  - shared/tasks.yaml
env:
  A: a
servers:
  web:
    host: 10.0.0.1
    tags: [frontend, ui]
  api:
    host: 10.0.0.2
    tags: [backend]
tasks:
  hello:
    cmd: echo hello
specs:
  fast:
    strategy: free
`,
		filepath.Join(configDir, "shared", "tasks.yaml"): `tasks:
  bye:
    cmd: echo bye
targets:
  backend:
    tags: [backend]
`,
		filepath.Join(userConfigDir, "config.yaml"): `env:
  B: b
`,
		filepath.Join(home, ".ssh", "config"): "",
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	config, err := dao.ReadConfig(
		filepath.Join(configDir, "sake.yaml"),
		// Written with a . in it, as a path can be
		userConfigDir+string(filepath.Separator)+"."+string(filepath.Separator)+"config.yaml",
		"",
		true,
	)
	if err != nil {
		t.Fatal(err)
	}

	got := overviewSections(&config)
	if len(got) != 2 {
		t.Fatalf("overviewSections() has %d sections, want 2", len(got))
	}

	wantFiles := tableSection{
		title: "--- Config ---",
		rows: [][2]string{
			{"Config", "~/work/sake.yaml"},
			{"User config", "~/.config/sake/config.yaml"},
			{"Imports", "shared/tasks.yaml"},
			{"SSH config", "~/.ssh/config"},
			{"Shell", "bash -c"},
		},
	}
	if !reflect.DeepEqual(got[0], wantFiles) {
		t.Errorf("files =\n%v\nwant\n%v", got[0], wantFiles)
	}

	// The resources that sake always has (the default spec, target and theme,
	// and SAKE_DIR and SAKE_PATH) are in the counts
	wantResources := tableSection{
		title: "--- Resources ---",
		rows: [][2]string{
			{"Servers", "2"},
			{"Tasks", "2"},
			{"Tags", "3"},
			{"Specs", "2"},
			{"Targets", "2"},
			{"Themes", "1"},
			{"Env", strconv.Itoa(len(config.Envs))},
		},
	}
	if !reflect.DeepEqual(got[1], wantResources) {
		t.Errorf("resources =\n%v\nwant\n%v", got[1], wantResources)
	}
}

func TestDisplayPath(t *testing.T) {
	home := filepath.Join("/", "home", "me")
	dir := filepath.Join(home, "work")
	for _, c := range []struct {
		path, want string
	}{
		{filepath.Join(dir, "shared", "tasks.yaml"), filepath.Join("shared", "tasks.yaml")},
		{filepath.Join(home, "other", "sake.yaml"), filepath.Join("~", "other", "sake.yaml")},
		{filepath.Join(home, "workshop", "sake.yaml"), filepath.Join("~", "workshop", "sake.yaml")},
		{filepath.Join("/", "etc", "sake.yaml"), filepath.Join("/", "etc", "sake.yaml")},
	} {
		if got := displayPath(dir, c.path, []string{home}); got != c.want {
			t.Errorf("displayPath(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

// A filter changes the number a pane shows to how many items it leaves, out of
// how many there are
func TestFilterShowsCountInTitle(t *testing.T) {
	setSelectionTestConfig(t)

	data := CreateServersData(selectionTestServers, []string{"web", "db"}, []string{"Server", "Host"}, 1, true, true, true, true)
	if got := data.ServerTableView.Root.GetTitle(); !strings.Contains(got, "Servers (2)") {
		t.Errorf("servers title is %q, want Servers (2)", got)
	}
	if got := data.TagView.Root.GetTitle(); !strings.Contains(got, "Tags (2)") {
		t.Errorf("tags title is %q, want Tags (2)", got)
	}

	*data.serverFilterValue = "we"
	data.filterServers()
	for name, got := range map[string]string{
		"table": data.ServerTableView.Root.GetTitle(),
		"tree":  data.ServerTreeView.Root.GetTitle(),
	} {
		if !strings.Contains(got, "Servers (1/2)") {
			t.Errorf("servers %s title is %q, want Servers (1/2)", name, got)
		}
	}

	*data.serverTagFilterValue = "d"
	data.filterTags()
	if got := data.TagView.Root.GetTitle(); !strings.Contains(got, "Tags (1/2)") {
		t.Errorf("tags title is %q, want Tags (1/2)", got)
	}

	tasks := CreateTasksData(selectionTestTasks, []string{"Task", "Description"}, 1, true, true, true)
	*tasks.taskFilterValue = "deploy"
	tasks.filterTasks()
	if got := tasks.TaskTableView.Root.GetTitle(); !strings.Contains(got, "Tasks (1/2)") {
		t.Errorf("tasks title is %q, want Tasks (1/2)", got)
	}

	// Clearing the filter shows every item again
	*tasks.taskFilterValue = ""
	tasks.filterTasks()
	if got := tasks.TaskTreeView.Root.GetTitle(); !strings.Contains(got, "Tasks (2)") {
		t.Errorf("tasks title is %q, want Tasks (2)", got)
	}
}

// A path is written with ~ against each home directory
func TestShortenHome(t *testing.T) {
	homes := []string{filepath.Join("/", "home", "me"), filepath.Join("/", "root")}
	for _, c := range []struct {
		path, want string
	}{
		{filepath.Join("/", "home", "me"), "~"},
		{filepath.Join("/", "home", "me", "work", "sake.yaml"), filepath.Join("~", "work", "sake.yaml")},
		{filepath.Join("/", "root", "sake.yaml"), filepath.Join("~", "sake.yaml")},
		{filepath.Join("/", "home", "mel", "sake.yaml"), filepath.Join("/", "home", "mel", "sake.yaml")},
	} {
		if got := shortenHome(c.path, homes); got != c.want {
			t.Errorf("shortenHome(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

// The width of the modal is in characters, not bytes
func TestSectionsSizeCountsCharacters(t *testing.T) {
	ascii := []tableSection{{title: "--- A ---", rows: [][2]string{{"Config", "/home/me/Projekt/Arende/sake.yaml"}}}}
	wide := []tableSection{{title: "--- A ---", rows: [][2]string{{"Config", "/home/me/Projekt/Ärende/sake.yaml"}}}}
	asciiWidth, _ := sectionsSize(ascii)
	wideWidth, _ := sectionsSize(wide)
	if asciiWidth != wideWidth {
		t.Errorf("the width with a wide character is %d, want %d", wideWidth, asciiWidth)
	}
}
