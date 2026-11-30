//go:build windows

package sshkeys

import (
	"fmt"
	"os/exec"
	"os/user"
	"strings"
	"syscall"
)

// restrictToOwner оставляет доступ к файлу только текущему пользователю:
// OpenSSH на Windows отвергает ключ, к которому есть доступ у других.
func restrictToOwner(path string) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	cmd := exec.Command("icacls", path, "/inheritance:r", "/grant:r", u.Username+":F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("icacls: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
