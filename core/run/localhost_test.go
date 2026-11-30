package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		dir  string
		want string // substring of the error, empty for no error
	}{
		{"", ""},
		{dir, ""},
		{filepath.Join(dir, "missing"), "chdir " + filepath.Join(dir, "missing") + ": no such file or directory"},
		{file, "chdir " + file + ": not a directory"},
	}

	for _, tt := range tests {
		err := checkDir(tt.dir)
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("checkDir(%q) = %v, want nil", tt.dir, err)
		case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
			t.Errorf("checkDir(%q) = %v, want %q", tt.dir, err, tt.want)
		}
	}
}

func TestIsRelativePathArg(t *testing.T) {
	for arg, want := range map[string]bool{
		"./wrap.sh":   true,
		"../bin/x":    true,
		"-c":          false,
		"bin/x":       false,
		"/bin/x":      false,
		".hidden":     false,
		"..something": false,
	} {
		if got := isRelativePathArg(arg); got != want {
			t.Errorf("isRelativePathArg(%q) = %v, want %v", arg, got, want)
		}
	}
}
