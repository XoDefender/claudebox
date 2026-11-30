//go:build !darwin && !windows

package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// other — рабочий стол Linux: не цель claudebox, но программа собирается и
// работает с тем, что есть (xdg-open, code из PATH).
type other struct{ home string }

// New — рабочий стол этой системы.
func New() Desktop {
	home, _ := os.UserHomeDir()
	return other{home: home}
}

func (other) Name() string { return "linux" }

func (other) FindCode() (string, bool) {
	p, err := exec.LookPath("code")
	return p, err == nil
}

func (other) InstallCode(ctx context.Context, progress func(done, total int64)) (string, error) {
	return "", ErrNoDesktop
}

func (o other) CodeSettingsPath() string {
	return filepath.Join(o.home, ".config", "Code", "User", "settings.json")
}

func (other) RunCode(ctx context.Context, cli string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, cli, args...).CombinedOutput()
	return string(out), err
}

func (other) PickFolder(prompt string) (string, error) {
	out, err := exec.Command("zenity", "--file-selection", "--directory", "--title", prompt).Output()
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(string(out)), nil
}

func (other) OpenURL(url string) error { return exec.Command("xdg-open", url).Start() }

func (other) OpenTerminal(title, remoteCmd string) error {
	return exec.Command("x-terminal-emulator", "-T", title, "-e", "ssh", "-t", "claudebox", remoteCmd).Start()
}

func (other) SSHClient() (string, bool) {
	p, err := exec.LookPath("ssh")
	return p, err == nil
}

func (other) Git() (string, bool) {
	p, err := exec.LookPath("git")
	return p, err == nil
}
