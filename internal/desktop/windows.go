//go:build windows

package desktop

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
)

type windows struct{}

// New — рабочий стол этой системы.
func New() Desktop { return windows{} }

func (windows) Name() string { return "windows" }

func (windows) FindCode() (string, bool) {
	var cands []string
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		cands = append(cands, filepath.Join(la, "Programs", "Microsoft VS Code", "bin", "code.cmd"))
	}
	for _, pf := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramW6432"), os.Getenv("ProgramFiles(x86)")} {
		if pf != "" {
			cands = append(cands, filepath.Join(pf, "Microsoft VS Code", "bin", "code.cmd"))
		}
	}
	for _, c := range cands {
		if exists(c) {
			return c, true
		}
	}
	if p, err := exec.LookPath("code.cmd"); err == nil {
		return p, true
	}
	return "", false
}

// InstallCode ставит VS Code установщиком для пользователя в тихом режиме —
// прав администратора не нужно.
func (w windows) InstallCode(ctx context.Context, progress func(done, total int64)) (string, error) {
	target := "win32-x64-user"
	if runtime.GOARCH == "arm64" {
		target = "win32-arm64-user"
	}
	tmp, err := os.MkdirTemp("", "claudebox-vscode-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	exe := filepath.Join(tmp, "VSCodeUserSetup.exe")
	if err := download(ctx, "https://update.code.visualstudio.com/latest/"+target+"/stable", exe, progress); err != nil {
		return "", fmt.Errorf("не удалось скачать VS Code: %w", err)
	}
	cmd := exec.CommandContext(ctx, exe, "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/MERGETASKS=!runcode,addtopath")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("установщик VS Code: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if cli, ok := w.FindCode(); ok {
		return cli, nil
	}
	return "", errors.New("VS Code установлен, но его командная строка не найдена")
}

func (windows) CodeSettingsPath() string {
	return filepath.Join(os.Getenv("APPDATA"), "Code", "User", "settings.json")
}

// RunCode запускает code.cmd. Каждый аргумент — в двойных кавычках: внутри
// них знаки cmd.exe (& | < > ^) не работают.
func (windows) RunCode(ctx context.Context, cli string, args ...string) (string, error) {
	parts := []string{`"` + cli + `"`}
	for _, a := range args {
		if strings.ContainsRune(a, '"') {
			return "", fmt.Errorf("в аргументе кавычка: %s", a)
		}
		parts = append(parts, `"`+a+`"`)
	}
	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = `C:\Windows\System32\cmd.exe`
	}
	cmd := exec.CommandContext(ctx, comspec)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:    `"` + comspec + `" /d /s /c "` + strings.Join(parts, " ") + `"`,
		HideWindow: true,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("code %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// encodedPS — скрипт PowerShell для -EncodedCommand (UTF-16LE в base64):
// без кавычек и экранирования в командной строке.
func encodedPS(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[2*i] = byte(c)
		b[2*i+1] = byte(c >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func psString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func (windows) PickFolder(prompt string) (string, error) {
	script := `[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$owner.ShowInTaskbar = $false
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = ` + psString(prompt) + `
$d.ShowNewFolderButton = $false
if ($d.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.SelectedPath) }
$owner.Dispose()`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodedPS(script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("окно выбора папки: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (windows) OpenURL(url string) error {
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url).Start()
}

// OpenTerminal — Windows Terminal, а без него — окно PowerShell.
func (w windows) OpenTerminal(title, remoteCmd string) error {
	ssh, ok := w.SSHClient()
	if !ok {
		ssh = "ssh"
	}
	if wt, err := exec.LookPath("wt.exe"); err == nil {
		return exec.Command(wt, "-w", "new", "new-tab", "--title", title, ssh, "-t", "claudebox", remoteCmd).Start()
	}
	script := "$Host.UI.RawUI.WindowTitle = " + psString(title) + "\n& " + psString(ssh) + " -t claudebox " + psString(remoteCmd)
	return exec.Command("cmd.exe", "/c", "start", "", "powershell.exe", "-NoExit", "-NoProfile", "-EncodedCommand", encodedPS(script)).Start()
}

func (windows) SSHClient() (string, bool) {
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", "OpenSSH", "ssh.exe")
		if exists(p) {
			return p, true
		}
	}
	p, err := exec.LookPath("ssh.exe")
	return p, err == nil
}

func (windows) Git() (string, bool) {
	if p, err := exec.LookPath("git.exe"); err == nil {
		return p, true
	}
	for _, pf := range []string{os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA") + `\Programs`} {
		p := filepath.Join(pf, "Git", "cmd", "git.exe")
		if exists(p) {
			return p, true
		}
	}
	return "", false
}
