// Package cli — разбор аргументов, меню стрелками, вопросы «да/нет» и вывод.
// Сами действия — в internal/ops.
package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"claudebox/internal/ops"
)

// Version — версия программы (ставится при сборке).
var Version = "dev"

type app struct {
	t   *Term
	ops *ops.Ops
	sig *interrupts
}

// command — действие меню и команда с тем же действием.
type command struct {
	name  string // команда
	args  string // аргументы для справки
	title string // пункт меню
	help  string
	run   func(a *app, ctx context.Context, args []string) error
}

var commands = []command{
	{"move", "[папка] [--copy] [--open]", "Перенести проект", "перенести папку проекта с компьютера на сервер", (*app).cmdMove},
	{"open", "[проект]", "Открыть проект", "открыть проект сервера в VS Code", (*app).cmdOpen},
	{"session", "[проект]", "Долгая задача", "Claude в сессии на сервере, которая не прерывается, когда ноутбук закрыт", (*app).cmdSession},
	{"browser", "", "Браузер на сервере", "открыть вкладку с браузером, который работает на сервере", (*app).cmdBrowser},
	{"login", "", "Войти в Claude", "вход в аккаунт Claude через браузер сервера", (*app).cmdLogin},
	{"sync-claude", "", "Перенести настройку Claude", "перенести скиллы, агентов, команды, CLAUDE.md и настройки с компьютера", (*app).cmdSync},
	{"add-computer", "[строка]", "Добавить компьютер", "добавить на сервер ключ нового компьютера", (*app).cmdAddComputer},
	{"check", "", "Проверить", "проверить связь, Claude, страну, память, место и VS Code", (*app).cmdCheck},
}

// Main — точка входа. Возвращает код выхода.
func Main(args []string) int {
	prepareConsole()
	env, err := ops.DefaultEnv()
	if err != nil {
		newTerm().Fail("Не удалось определить папки пользователя: " + err.Error())
		return 1
	}
	return Run(args, env)
}

// Run выполняет команду в окружении env (в тестах — с подменённым рабочим
// столом и временными папками).
func Run(args []string, env ops.Env) int {
	t := newTerm()
	a := &app{t: t, ops: ops.New(env), sig: newInterrupts(t)}
	ctx := context.Background()

	if len(args) == 0 {
		if !t.tty {
			a.usage()
			return 0
		}
		return a.exit(a.menu(ctx))
	}
	name, rest := args[0], args[1:]
	switch name {
	case "setup":
		return a.exit(a.cmdSetup(ctx, rest))
	case "help", "-h", "--help":
		a.usage()
		return 0
	case "version", "--version", "-v":
		t.Println("claudebox " + Version)
		return 0
	}
	for _, c := range commands {
		if c.name == name {
			return a.exit(c.run(a, ctx, rest))
		}
	}
	t.Fail("Нет такой команды: " + name)
	a.usage()
	return 2
}

func (a *app) usage() {
	t := a.t
	t.Println("claudebox — свой зарубежный сервер для Claude Code.")
	t.Println()
	t.Println("Без аргументов — меню стрелками. Команды:")
	t.Printf("  %-44s %s\n", "claudebox setup [адрес]", "установка и повторная настройка сервера")
	for _, c := range commands {
		t.Printf("  %-44s %s\n", strings.TrimSpace("claudebox "+c.name+" "+c.args), c.help)
	}
	t.Printf("  %-44s %s\n", "claudebox version", "версия программы")
	t.Println()
	t.Println("Инструкция: setup/README.md в репозитории claudebox.")
}

// exit печатает ошибку: что случилось и что делать, ниже — подробности.
func (a *app) exit(err error) int {
	if err == nil {
		return 0
	}
	a.printErr(err)
	return 1
}

func (a *app) printErr(err error) {
	t := a.t
	if errors.Is(err, context.Canceled) {
		t.Fail("Прервано.")
		return
	}
	var p *ops.Problem
	if errors.As(err, &p) {
		t.Fail(p.What)
		if p.Do != "" {
			t.Println("  Что делать: " + p.Do)
		}
		if d := strings.TrimSpace(p.Detail); d != "" {
			t.Println()
			t.Println(t.c(cDim, "  Подробности:"))
			for _, l := range strings.Split(d, "\n") {
				t.Println(t.c(cDim, "    "+l))
			}
		}
		return
	}
	var ns *ops.NotEnoughSpaceError
	if errors.As(err, &ns) {
		t.Fail(fmt.Sprintf("Не хватает места на сервере: нужно %s, свободно %s", ops.FormatBytes(ns.Need), ops.FormatBytes(ns.Free)))
		t.Println("  Что делать: удали ненужные проекты и образы Docker на сервере (docker system prune) или увеличь диск в панели провайдера")
		return
	}
	t.Fail(err.Error())
}

// menu — меню стрелками со строкой о сервере сверху.
func (a *app) menu(ctx context.Context) error {
	t := a.t
	cfg, _ := a.ops.Store.Load()
	if cfg.Addr == "" {
		t.Println("claudebox ещё не настроен на этом компьютере.")
		if !t.Confirm("Настроить сервер сейчас?", true) {
			return nil
		}
		return a.cmdSetup(ctx, nil)
	}
	t.Println(t.c(cDim, "Подключаюсь к серверу…"))
	h := a.ops.Status(ctx)
	last := 0
	for {
		titles := make([]string, len(commands))
		for i, c := range commands {
			titles[i] = c.title
		}
		t.Printf("\x1b[H\x1b[2J")
		header := []string{t.c(cBold, "claudebox") + "  " + a.headerLine(h), ""}
		idx, ok, err := t.Choose(header, titles, last, "↑↓ — выбрать, Enter — выполнить, q — выйти")
		if err != nil || !ok {
			return err
		}
		last = idx
		c := commands[idx]
		t.Println()
		t.Println(t.c(cBold, c.title))
		if err := c.run(a, ctx, nil); err != nil {
			a.printErr(err)
		}
		if c.name == "login" || c.name == "check" {
			h = a.ops.Status(ctx)
		}
		t.Println()
		t.WaitEnter(t.c(cDim, "Enter — назад в меню "))
	}
}

func (a *app) headerLine(h ops.Header) string {
	t := a.t
	parts := []string{"сервер " + h.Addr}
	if !h.Online {
		msg := "нет связи"
		var p *ops.Problem
		if errors.As(h.Err, &p) {
			msg += ": " + p.What
		}
		return strings.Join(parts, "") + " · " + t.c(cRed, msg)
	}
	if h.Country != "" {
		parts = append(parts, "Claude видит: "+h.Country)
	} else {
		parts = append(parts, t.c(cYell, "страна не определилась"))
	}
	if h.Account != "" {
		parts = append(parts, "аккаунт: "+h.Account)
	} else {
		parts = append(parts, t.c(cYell, "в Claude не вошёл"))
	}
	return strings.Join(parts, " · ")
}

// connect подключается к серверу с подписью для ученика.
func (a *app) connect(ctx context.Context) (serverConn, error) {
	return a.ops.Connect(ctx)
}

