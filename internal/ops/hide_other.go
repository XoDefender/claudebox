//go:build !windows

package ops

import "os/exec"

func hideWindow(*exec.Cmd) {}
