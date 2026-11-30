//go:build !windows

package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDirNoSearchPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can enter any directory")
	}

	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	err := checkDir(dir)
	if err == nil || !strings.Contains(err.Error(), "chdir "+dir+": permission denied") {
		t.Fatalf("checkDir(%q) = %v, want a chdir permission denied error", dir, err)
	}
}
