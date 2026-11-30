package ops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"

	"claudebox/internal/server"
	"claudebox/internal/vscode"
)

// VSCodeResult — итог настройки VS Code.
type VSCodeResult struct {
	Installed bool // VS Code поставлен сейчас
	Opened    bool // окно, подключённое к серверу, открыто
}

// machineSettings — настройки машины VS Code на сервере.
const machineSettings = `$HOME/.vscode-server/data/Machine/settings.json`

// SetupVSCode ставит VS Code (если его нет) и Remote-SSH, дописывает свои
// настройки (платформа сервера, расширение Claude Code на сервер), профиль
// терминала «Claude — долгая задача» на сервере и, если open, открывает окно,
// подключённое к серверу.
func (o *Ops) SetupVSCode(ctx context.Context, srv server.Server, ui UI, open bool) (*VSCodeResult, error) {
	res := &VSCodeResult{}
	cli, ok := o.Desktop.FindCode()
	if !ok {
		ui.Note("VS Code на компьютере нет — ставлю (в папку пользователя, без прав администратора)…")
		var err error
		cli, err = o.Desktop.InstallCode(ctx, func(done, total int64) { ui.Progress("Скачиваю VS Code", done, total) })
		if err != nil {
			return nil, problem("Не удалось поставить VS Code", "поставь его с code.visualstudio.com и запусти claudebox setup ещё раз", err)
		}
		res.Installed = true
		ui.Info("VS Code установлен")
	}

	exts, _ := o.Desktop.RunCode(ctx, cli, "--list-extensions")
	if !strings.Contains(strings.ToLower(exts), vscode.RemoteSSH) {
		ui.Note("Ставлю расширение Remote-SSH…")
		if _, err := o.Desktop.RunCode(ctx, cli, "--install-extension", vscode.RemoteSSH); err != nil {
			return nil, problem("Не удалось поставить расширение Remote-SSH в VS Code", "поставь его в VS Code: Расширения → Remote - SSH, и запусти claudebox setup ещё раз", err)
		}
	}
	ui.Info("Remote-SSH установлен")

	changed, bak, err := vscode.ApplyFile(o.Desktop.CodeSettingsPath(), vscode.UserManual, vscode.UserEdits()...)
	var un *vscode.UnparsableError
	switch {
	case errors.As(err, &un):
		ui.Warn("Файл настроек VS Code " + un.Path + " не разбирается — claudebox его не трогал. Допиши в него руками:\n" + vscode.UserManual)
	case err != nil:
		return nil, problem("Не удалось записать настройки VS Code", "проверь, что файл "+o.Desktop.CodeSettingsPath()+" доступен для записи", err)
	case changed && bak != "":
		ui.Info("Настройки VS Code дополнены (прежние сохранены: " + bak + ")")
	case changed:
		ui.Info("Настройки VS Code дополнены")
	}

	home, err := remoteHome(ctx, srv)
	if err != nil {
		return nil, err
	}
	if err := ensureHelpers(ctx, srv); err != nil {
		return nil, err
	}
	if err := writeMachineSettings(ctx, srv, SessionPath(home)); err != nil {
		ui.Warn("Профиль терминала «" + vscode.SessionProfile + "» на сервере не записан: " + err.Error())
	} else {
		ui.Info("В VS Code на сервере есть терминал «" + vscode.SessionProfile + "»")
	}

	if open {
		if err := o.OpenInVSCode(ctx, home+"/projects"); err != nil {
			return res, err
		}
		res.Opened = true
		ui.Info("Открыто окно VS Code, подключённое к серверу. Расширение Claude Code поставится на сервер само при подключении.")
	}
	return res, nil
}

// writeMachineSettings дописывает профиль терминала в настройки машины на
// сервере; остальные настройки не трогаются, прежний файл сохраняется рядом.
func writeMachineSettings(ctx context.Context, srv server.Server, sessionPath string) error {
	cur, err := server.Output(ctx, srv, `cat "`+machineSettings+`" 2>/dev/null || true`)
	if err != nil {
		return err
	}
	out, changed, err := vscode.Apply([]byte(cur), vscode.MachineEdits(sessionPath)...)
	if err != nil {
		return errors.New("настройки машины на сервере не разбираются — не тронуты")
	}
	if !changed {
		return nil
	}
	script := `f="` + machineSettings + `"; mkdir -p "$(dirname "$f")" && { [ ! -s "$f" ] || cp "$f" "$f.claudebox.bak"; } && cat > "$f.claudebox-tmp" && mv "$f.claudebox-tmp" "$f"`
	_, err = server.OutputIn(ctx, srv, script, bytes.NewReader(out))
	return err
}

func readFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}
