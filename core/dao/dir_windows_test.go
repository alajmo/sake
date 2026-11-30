package dao

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/alajmo/sake/core"
)

func TestResolveLocalDirWindows(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}

	tests := []struct {
		dir  string
		want string
	}{
		{`~\code`, filepath.Join(home, "code")},
		{`/opt`, `C:\opt`},
		{`\opt`, `C:\opt`},
		{`D:\opt`, `D:\opt`},
		{`build`, `C:\proj\build`},
	}

	for _, tt := range tests {
		if got := ResolveLocalDir(tt.dir, `C:\proj`); got != tt.want {
			t.Errorf("ResolveLocalDir(%q) = %q, want %q", tt.dir, got, tt.want)
		}
	}
}

func TestParseDirsDriveRelative(t *testing.T) {
	for _, data := range []string{"ldir: 'D:build'", "local_dir: 'D:'"} {
		_, _, errs := parseDirsYAML(t, data)
		var driveRelative *core.DirDriveRelative
		if len(errs) != 1 || !errors.As(errs[0], &driveRelative) {
			t.Errorf("%s: got %v, want a DirDriveRelative error", data, errs)
		}
	}

	if _, _, errs := parseDirsYAML(t, `ldir: 'D:\build'`); len(errs) > 0 {
		t.Errorf("D:\\build: unexpected errors %v", errs)
	}
}
