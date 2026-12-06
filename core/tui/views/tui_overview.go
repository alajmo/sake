package views

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/rivo/tview"

	"github.com/alajmo/sake/core"
	"github.com/alajmo/sake/core/dao"
	"github.com/alajmo/sake/core/tui/components"
	"github.com/alajmo/sake/core/tui/misc"
)

// ShowOverviewModal shows the config files that are read, and how many
// servers, tasks and other resources they have.
func ShowOverviewModal() {
	sections := overviewSections(misc.Config)

	table := tview.NewTable()
	table.SetEvaluateAllRows(true)
	table.SetBackgroundColor(misc.STYLE_DEFAULT.Bg)
	fillSectionsTable(table, sections)

	width, height := sectionsSize(sections)
	components.OpenModal("overview-modal", "Overview", table, width, height)
	misc.App.SetFocus(table)
}

// overviewSections are the rows of the overview of the config
func overviewSections(config *dao.Config) []tableSection {
	home, _ := os.UserHomeDir()
	dir := filepath.Dir(config.Path)

	// The user config is among the configs that are read, when there is one
	userConfig := ""
	if config.UserConfigFile != nil {
		if path, err := core.GetAbsolutePath(dir, *config.UserConfigFile, ""); err == nil {
			userConfig = filepath.Clean(path)
		}
	}

	files := tableSection{
		title: "--- Config ---",
		rows:  [][2]string{{"Config", shortenHome(config.Path, home)}},
	}
	var imports []string
	for _, path := range config.ConfigPaths {
		if path == config.Path || slices.Contains(imports, path) {
			continue
		}
		if path == userConfig {
			files.rows = append(files.rows, [2]string{"User config", shortenHome(path, home)})
			continue
		}
		imports = append(imports, path)
	}
	for i, path := range imports {
		label := ""
		if i == 0 {
			label = "Imports"
		}
		files.rows = append(files.rows, [2]string{label, displayPath(dir, path, home)})
	}
	if config.SSHConfigFile != nil {
		files.rows = append(files.rows, [2]string{"SSH config", shortenHome(*config.SSHConfigFile, home)})
	}
	shell := dao.DEFAULT_SHELL
	if config.Shell != "" {
		shell = config.Shell
	}
	files.rows = append(files.rows, [2]string{"Shell", shell})

	count := func(n int) string { return strconv.Itoa(n) }
	resources := tableSection{
		title: "--- Resources ---",
		rows: [][2]string{
			{"Servers", count(len(config.Servers))},
			{"Tasks", count(len(config.Tasks))},
			{"Tags", count(len(config.GetTags()))},
			{"Specs", count(len(config.Specs))},
			{"Targets", count(len(config.Targets))},
			{"Themes", count(len(config.Themes))},
			{"Env", count(len(config.Envs))},
		},
	}

	return []tableSection{files, resources}
}

// sectionsSize is the width and height of a modal that shows the sections
func sectionsSize(sections []tableSection) (int, int) {
	labelWidth, textWidth, rows := 0, 0, 0
	for i, section := range sections {
		if i > 0 {
			rows++
		}
		rows++
		textWidth = max(textWidth, len(section.title))
		for _, row := range section.rows {
			labelWidth = max(labelWidth, len(row[0]))
			textWidth = max(textWidth, len(row[1]))
			rows++
		}
	}

	// The border and padding of the modal, the space after the label, and one
	// more column, as the last column is drawn one short otherwise
	return labelWidth + 2 + textWidth + 7, rows + 4
}

// displayPath is the path of a config, relative to the directory of the main
// config when it's in it
func displayPath(dir string, path string, home string) string {
	rel, err := filepath.Rel(dir, path)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel
	}
	return shortenHome(path, home)
}

// shortenHome writes a path in the home directory with ~
func shortenHome(path string, home string) string {
	if home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
		return filepath.Join("~", rest)
	}
	return path
}
