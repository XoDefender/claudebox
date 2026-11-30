//go:build live

// Живая проверка команд claudebox против настроенного сервера (например,
// оставленного живым тестом ops: CLAUDEBOX_LIVE_KEEP=1 и
// CLAUDEBOX_LIVE_COMPUTER=<папка>). Рабочий стол подменён: VS Code, терминал
// и браузер компьютера не запускаются.
//
//	CLAUDEBOX_SMOKE_COMPUTER=<папка> tools/go test -tags live -run TestLiveCommands -v ./internal/cli/
package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"claudebox/internal/config"
	"claudebox/internal/ops"
)

type smokeDesktop struct{ calls []string }

func (d *smokeDesktop) FindCode() (string, bool) { return "code", true }
func (d *smokeDesktop) InstallCode(context.Context, func(int64, int64)) (string, error) {
	return "code", nil
}
func (d *smokeDesktop) CodeSettingsPath() string { return filepath.Join(os.TempDir(), "claudebox-smoke-settings.json") }
func (d *smokeDesktop) RunCode(_ context.Context, _ string, args ...string) (string, error) {
	d.calls = append(d.calls, "code "+strings.Join(args, " "))
	return "ms-vscode-remote.remote-ssh\n", nil
}
func (d *smokeDesktop) PickFolder(string) (string, error) { return "", nil }
func (d *smokeDesktop) OpenURL(u string) error            { d.calls = append(d.calls, "open "+u); return nil }
func (d *smokeDesktop) OpenTerminal(title, cmd string) error {
	d.calls = append(d.calls, "terminal "+title+" | "+cmd)
	return nil
}
func (d *smokeDesktop) SSHClient() (string, bool) { return "", false }
func (d *smokeDesktop) Git() (string, bool)       { return "", false }
func (d *smokeDesktop) Name() string               { return "smoke" }

func TestLiveCommands(t *testing.T) {
	comp := os.Getenv("CLAUDEBOX_SMOKE_COMPUTER")
	if comp == "" {
		t.Skip("CLAUDEBOX_SMOKE_COMPUTER не задан")
	}
	desk := &smokeDesktop{}
	env, err := ops.DefaultEnv()
	if err != nil {
		t.Fatal(err)
	}
	env.SSHDir = filepath.Join(comp, ".ssh")
	env.ClaudeDir = filepath.Join(comp, ".claude")
	env.Store = config.Store{Dir: filepath.Join(comp, "config")}
	env.Desktop = desk

	proj := filepath.Join(t.TempDir(), "smoke-app")
	os.MkdirAll(filepath.Join(proj, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(proj, "index.js"), []byte("console.log('hi')\n"), 0o644)
	os.WriteFile(filepath.Join(proj, ".env"), []byte("A=1\n"), 0o644)

	steps := []struct {
		args []string
		code int
	}{
		{[]string{"version"}, 0},
		{[]string{"move", proj, "--open"}, 0},
		{[]string{"move", proj}, 1},           // имя занято, без терминала — подсказка и код 1
		{[]string{"move", proj, "--copy"}, 0}, // рядом как smoke-app-2
		{[]string{"open", "smoke-app"}, 0},
		{[]string{"open", "нет-такого"}, 1},
		{[]string{"session", "smoke-app"}, 1}, // на компьютере нет ssh — объяснение
		{[]string{"sync-claude"}, 0},
		{[]string{"add-computer", "это не ключ"}, 1},
		{[]string{"add-computer", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl smoke"}, 0},
		{[]string{"add-computer", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl smoke"}, 0},
		{[]string{"check"}, 1}, // не вошёл в Claude и нет ssh — есть проблемы
		{[]string{"нет-такой-команды"}, 2},
	}
	for _, s := range steps {
		t.Logf("$ claudebox %s", strings.Join(s.args, " "))
		if got := Run(s.args, env); got != s.code {
			t.Errorf("claudebox %s: код %d, ждали %d", strings.Join(s.args, " "), got, s.code)
		}
	}
	t.Logf("рабочий стол: %s", strings.Join(desk.calls, "\n"))
	opened := strings.Join(desk.calls, "\n")
	if !strings.Contains(opened, "code --remote ssh-remote+claudebox /home/dev/projects/smoke-app") {
		t.Error("проект не открыт в VS Code")
	}
}
