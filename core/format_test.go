package core

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/alajmo/sake"

// Every Go file is formatted as gofmt does, and its imports are in groups of
// the standard library, other modules and sake's own, in that order, as
// goimports -local github.com/alajmo/sake groups them. Run `make gofmt` to fix
// the files it lists.
func TestGoFilesAreFormatted(t *testing.T) {
	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Not sake's own code: version control, build output and
			// dependencies
			if slices.Contains([]string{".git", "dist", "vendor", "node_modules"}, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		name := strings.TrimPrefix(path, root+string(filepath.Separator))
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		formatted, err := format.Source(src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return nil
		}
		if !bytes.Equal(src, formatted) {
			t.Errorf("%s isn't formatted, run `make gofmt`", name)
		}
		if problem := importGroupProblem(path, src); problem != "" {
			t.Errorf("%s: %s, run `make gofmt`", name, problem)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// importKind is the group an import belongs in: 0 the standard library, 1 other
// modules and 2 sake's own
func importKind(path string) int {
	if path == modulePath || strings.HasPrefix(path, modulePath+"/") {
		return 2
	}
	// The standard library has no dot in the first element of its paths
	if first, _, _ := strings.Cut(path, "/"); !strings.Contains(first, ".") {
		return 0
	}
	return 1
}

// importGroupProblem describes how the imports of a file are grouped wrong,
// or is empty: a group, which blank lines separate, holds only one kind, and
// the groups are in the order of the kinds
func importGroupProblem(filename string, src []byte) string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return err.Error()
	}

	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.IMPORT {
			continue
		}

		lastKind, lastLine := -1, 0
		groupKind := -1
		for _, spec := range gen.Specs {
			imp := spec.(*ast.ImportSpec)
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err.Error()
			}
			kind := importKind(path)

			// A blank line, not counting a comment on the import, starts a group
			start := imp.Pos()
			if imp.Doc != nil {
				start = imp.Doc.Pos()
			}
			startLine := fset.Position(start).Line
			if lastLine != 0 && startLine-lastLine > 1 {
				groupKind = -1
			}
			lastLine = fset.Position(imp.End()).Line

			switch {
			case groupKind != -1 && kind != groupKind:
				return "the import " + strconv.Quote(path) + " is in a group with another kind of import, the standard library, other modules and sake's own are separate groups"
			case groupKind == -1 && kind < lastKind:
				return "the import " + strconv.Quote(path) + " is in a group after one it should come before: the standard library, other modules, sake's own"
			}
			groupKind = kind
			lastKind = kind
		}
	}
	return ""
}
