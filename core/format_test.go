package core

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/imports"
)

// Every Go file is formatted as goimports -local github.com/alajmo/sake does:
// as gofmt, with the imports in three groups, the standard library, other
// modules and sake's own. Run `make gofmt` to fix the files it lists.
func TestGoFilesAreFormatted(t *testing.T) {
	previous := imports.LocalPrefix
	imports.LocalPrefix = "github.com/alajmo/sake"
	t.Cleanup(func() { imports.LocalPrefix = previous })

	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Not sake's own code: version control, build output and
			// dependencies
			switch d.Name() {
			case ".git", "dist", "vendor", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// Only format and group the imports, as adding or removing one is for the
		// compiler to complain about
		formatted, err := imports.Process(path, src, &imports.Options{Comments: true, TabIndent: true, TabWidth: 8, FormatOnly: true})
		if err != nil {
			t.Errorf("%s: %v", path, err)
		} else if !bytes.Equal(src, formatted) {
			t.Errorf("%s isn't formatted, run `make gofmt`", strings.TrimPrefix(path, root+string(filepath.Separator)))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
