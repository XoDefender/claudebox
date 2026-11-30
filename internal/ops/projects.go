package ops

import (
	"context"
	"encoding/base64"
	"sort"
	"strings"

	"claudebox/internal/server"
	"claudebox/internal/vscode"
)

// ErrNoProjects — на сервере пока нет проектов.
var ErrNoProjects = &Problem{What: "На сервере пока нет проектов — перенеси первый", Do: "claudebox → «Перенести проект» (или claudebox move)"}

// Projects — проекты на сервере: папки в ~/projects.
func (o *Ops) Projects(ctx context.Context, srv server.Server) ([]string, error) {
	out, err := server.Output(ctx, srv, `d="$HOME/projects"; [ -d "$d" ] || exit 0
for p in "$d"/*; do
	[ -d "$p" ] && printf '%s\n' "${p##*/}"
done
exit 0`)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimRight(l, "\r"); l != "" {
			names = append(names, l)
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	return names, nil
}

// ProjectPath — путь проекта на сервере.
func (o *Ops) ProjectPath(ctx context.Context, srv server.Server, name string) (string, error) {
	home, err := remoteHome(ctx, srv)
	if err != nil {
		return "", err
	}
	return home + "/projects/" + name, nil
}

// requireProject проверяет, что проект есть на сервере.
func (o *Ops) requireProject(ctx context.Context, srv server.Server, name string) error {
	names, err := o.Projects(ctx, srv)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return ErrNoProjects
	}
	if !contains(names, name) {
		return &Problem{What: "Проекта «" + name + "» на сервере нет", Do: "проекты на сервере: " + strings.Join(names, ", ")}
	}
	return nil
}

// OpenInVSCode открывает папку на сервере в VS Code, подключённом к серверу.
func (o *Ops) OpenInVSCode(ctx context.Context, remotePath string) error {
	cli, ok := o.Desktop.FindCode()
	if !ok {
		return &Problem{What: "VS Code на компьютере не найден", Do: "запусти claudebox setup — он поставит VS Code"}
	}
	if _, err := o.Desktop.RunCode(ctx, cli, "--remote", "ssh-remote+"+vscode.HostAlias, remotePath); err != nil {
		return problem("VS Code не открылся", "открой VS Code сам: Remote-SSH → claudebox → "+remotePath, err)
	}
	return nil
}

// OpenProject открывает проект сервера в VS Code.
func (o *Ops) OpenProject(ctx context.Context, srv server.Server, name string) error {
	if err := o.requireProject(ctx, srv, name); err != nil {
		return err
	}
	path, err := o.ProjectPath(ctx, srv, name)
	if err != nil {
		return err
	}
	return o.OpenInVSCode(ctx, path)
}

// SessionName — имя сессии долгой задачи для папки проекта (его считает
// вспомогательная команда на сервере — та же, что подключает к сессии).
func (o *Ops) SessionName(ctx context.Context, srv server.Server, folder string) (string, error) {
	if err := ensureHelpers(ctx, srv); err != nil {
		return "", err
	}
	out, err := server.Output(ctx, srv, `"$HOME/.claudebox/bin/claudebox-session" --name `+server.Quote(folder))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// SessionCommand — команда на сервере, которая подключает к сессии проекта.
// Имя — в base64: так его не исказят оболочки компьютера и сервера.
func SessionCommand(project string) string {
	return "~/.claudebox/bin/claudebox-session --b64 " + base64.StdEncoding.EncodeToString([]byte(project))
}

// LongTask открывает системный терминал с Claude в сессии проекта на сервере.
// Возвращает имя сессии.
func (o *Ops) LongTask(ctx context.Context, srv server.Server, project string) (string, error) {
	if err := o.requireProject(ctx, srv, project); err != nil {
		return "", err
	}
	name, err := o.SessionName(ctx, srv, project)
	if err != nil {
		return "", err
	}
	if _, ok := o.Desktop.SSHClient(); !ok {
		return "", &Problem{
			What: "На компьютере нет программы ssh (клиента OpenSSH) — терминал долгой задачи не подключится",
			Do:   "на Windows: Параметры → Система → Дополнительные компоненты → «Клиент OpenSSH»",
		}
	}
	if err := o.Desktop.OpenTerminal("Claude — "+project, SessionCommand(project)); err != nil {
		return "", problem("Не удалось открыть терминал", "открой терминал сам и выполни: ssh -t claudebox '"+SessionCommand(project)+"'", err)
	}
	return name, nil
}
