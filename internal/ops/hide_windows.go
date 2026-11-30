//go:build windows

package ops

import (
	"os/exec"
	"syscall"
)

// hideWindow — консольная программа без своего окна.
func hideWindow(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
