//go:build windows
// +build windows

package run

import (
	"github.com/alajmo/sake/core/dao"
)

func SSHToServer(server dao.Server, disableVerifyHost bool, knownHostFile string) error {
	return nil
}

func ExecTTY(cmd string, envs []string, workDir string) error {
	return nil
}

// relativePathPrefixes mark a shell argument as an explicitly relative path.
var relativePathPrefixes = []string{"./", "../", `.\`, `..\`}

// checkDirAccess returns an error if dir can't be entered. Windows has no
// search permission to check up front.
func checkDirAccess(dir string) error {
	return nil
}
