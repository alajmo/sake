//go:build windows

package run

import (
	"testing"

	"github.com/alajmo/sake/core/dao"
)

// sake ssh and attach: true fail on Windows instead of reporting success
func TestSSHToServerFailsOnWindows(t *testing.T) {
	if err := SSHToServer(dao.Server{Host: "h", User: "u", Port: 22}, false, "", ""); err == nil {
		t.Error("SSHToServer returned nil on Windows")
	}
}
