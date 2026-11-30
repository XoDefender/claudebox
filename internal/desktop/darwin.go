//go:build darwin

package desktop

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type macos struct{ home string }

// New — рабочий стол этой системы.
func New() Desktop {
	home, _ := os.UserHomeDir()
	return macos{home: home}
}

func (macos) Name() string { return "macos" }

const codeAppName = "Visual Studio Code.app"
const codeCLIRel = "Contents/Resources/app/bin/code"

func (m macos) FindCode() (string, bool) {
	for _, app := range []string{
		filepath.Join(m.home, "Applications", codeAppName),
		filepath.Join("/Applications", codeAppName),
	} {
		if cli := filepath.Join(app, codeCLIRel); exists(cli) {
			return cli, true
		}
	}
	if p, err := exec.LookPath("code"); err == nil {
		return p, true
	}
	return "", false
}

// InstallCode скачивает архив приложения и раскладывает его в «Программы»
// пользователя (~/Applications) — прав администратора не нужно.
func (m macos) InstallCode(ctx context.Context, progress func(done, total int64)) (string, error) {
	apps := filepath.Join(m.home, "Applications")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "claudebox-vscode-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	zip := filepath.Join(tmp, "vscode.zip")
	if err := download(ctx, "https://update.code.visualstudio.com/latest/darwin-universal/stable", zip, progress); err != nil {
		return "", fmt.Errorf("не удалось скачать VS Code: %w", err)
	}
	out, err := exec.CommandContext(ctx, "ditto", "-x", "-k", zip, tmp).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("не удалось распаковать VS Code: %v: %s", err, strings.TrimSpace(string(out)))
	}
	dst := filepath.Join(apps, codeAppName)
	if exists(dst) {
		if err := os.RemoveAll(dst); err != nil {
			return "", err
		}
	}
	if err := os.Rename(filepath.Join(tmp, codeAppName), dst); err != nil {
		return "", err
	}
	cli := filepath.Join(dst, codeCLIRel)
	if !exists(cli) {
		return "", fmt.Errorf("в скачанном VS Code нет командной строки %s", cli)
	}
	return cli, nil
}

func (m macos) CodeSettingsPath() string {
	return filepath.Join(m.home, "Library", "Application Support", "Code", "User", "settings.json")
}

func (macos) RunCode(ctx context.Context, cli string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, cli, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %v: %s", filepath.Base(cli), strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (macos) PickFolder(prompt string) (string, error) {
	script := fmt.Sprintf(`POSIX path of (choose folder with prompt %s)`, appleString(prompt))
	out, err := exec.Command("osascript", "-e", "activate", "-e", script).CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "-128") {
			return "", nil
		}
		return "", fmt.Errorf("окно выбора папки: %v: %s", err, strings.TrimSpace(string(out)))
	}
	p := strings.TrimRight(strings.TrimSpace(string(out)), "/")
	return p, nil
}

func appleString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func (macos) OpenURL(url string) error {
	return exec.Command("open", url).Run()
}

// OpenTerminal открывает Терминал файлом .command: так не нужно разрешение
// на управление другими программами.
func (m macos) OpenTerminal(title, remoteCmd string) error {
	dir := filepath.Join(m.home, "Library", "Caches", "claudebox")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	ssh, _ := m.SSHClient()
	f := filepath.Join(dir, "session.command")
	body := fmt.Sprintf("#!/bin/bash\nprintf '\\033]0;%%s\\007' %s\nexec %s -t claudebox %s\n",
		shellQuote(title), shellQuote(ssh), shellQuote(remoteCmd))
	if err := os.WriteFile(f, []byte(body), 0o700); err != nil {
		return err
	}
	return exec.Command("open", "-a", "Terminal", f).Run()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (macos) SSHClient() (string, bool) {
	if exists("/usr/bin/ssh") {
		return "/usr/bin/ssh", true
	}
	p, err := exec.LookPath("ssh")
	return p, err == nil
}

// Git — git, который не вызовет окно установки инструментов разработчика:
// /usr/bin/git без них — заглушка.
func (macos) Git() (string, bool) {
	p, err := exec.LookPath("git")
	if err != nil {
		return "", false
	}
	if p == "/usr/bin/git" {
		if exec.Command("xcode-select", "-p").Run() != nil {
			return "", false
		}
	}
	return p, true
}
