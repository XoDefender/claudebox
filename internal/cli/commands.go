package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"claudebox/internal/ops"
	"claudebox/internal/server"
)

type serverConn = server.Server

// uiAdapter — ход операций в терминал.
type uiAdapter struct{ a *app }

func (u uiAdapter) Step(n, total int, title string) {
	u.a.t.Println()
	u.a.t.Println(u.a.t.c(cBold, fmt.Sprintf("[%d/%d] %s", n, total, title)))
}
func (u uiAdapter) Info(msg string) { u.a.t.OK(msg) }
func (u uiAdapter) Warn(msg string) { u.a.t.Warn(msg) }
func (u uiAdapter) Note(msg string) { u.a.t.Note(msg) }
func (u uiAdapter) Progress(label string, done, total int64) {
	u.a.t.Progress(label, done, total, ops.FormatBytes)
}

// setupUI — вопросы установки.
type setupUI struct{ uiAdapter }

func (u setupUI) AskPassword(host string) (string, error) {
	if pw := os.Getenv("CLAUDEBOX_PASSWORD"); pw != "" {
		return pw, nil
	}
	pw, err := u.a.t.ReadPassword("  Пароль root сервера " + host + " из письма провайдера (при вводе не отображается): ")
	if errors.Is(err, ErrNoTTY) {
		return "", &ops.Problem{What: "Пароль root вводит сам ученик", Do: "запусти claudebox setup в окне терминала (на Windows — PowerShell) и введи пароль там"}
	}
	if err == nil && pw == "" {
		return "", &ops.Problem{What: "Пароль не введён", Do: "запусти claudebox setup ещё раз и введи пароль root из письма провайдера"}
	}
	return pw, err
}

func (u setupUI) Confirm(q string) bool { return u.a.t.Confirm(q, false) }

func (u setupUI) ShowNewComputerKey(pub, consoleCmd string) {
	t := u.a.t
	t.Println()
	t.Warn("Сервер уже настроен и не принимает пароль — значит, это новый компьютер. Его ключ нужно добавить на сервер одним из двух способов:")
	t.Println()
	t.Println("  1) На уже подключённом компьютере: claudebox → «Добавить компьютер» и вставь строку:")
	t.Println()
	t.Println("     " + t.c(cCyan, pub))
	t.Println()
	t.Println("  2) Или в веб-консоли сервера в панели провайдера (там пароль root работает): войди как root и вставь команду:")
	t.Println()
	t.Println("     " + t.c(cCyan, consoleCmd))
	t.Println()
	t.Println(t.c(cDim, "     Если консоль не вставляет текст: у многих провайдеров есть кнопка «Paste»/«Вставить текст» или меню над окном консоли."))
	t.Println()
	t.Note("Жду, пока ключ добавят, — дальше всё продолжится само. Ctrl+C — отменить.")
}

func (u setupUI) Interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	return u.a.sig.Scope(ctx)
}

func (a *app) cmdSetup(ctx context.Context, args []string) error {
	t := a.t
	addr := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--host":
			if i+1 < len(args) {
				addr = args[i+1]
				i++
			}
		default:
			if !strings.HasPrefix(args[i], "-") {
				addr = args[i]
			}
		}
	}
	t.Println(t.c(cBold, "claudebox — сервер для Claude Code"))
	cfg, _ := a.ops.Store.Load()
	if addr == "" {
		addr = os.Getenv("CLAUDEBOX_HOST")
	}
	if addr == "" {
		if !t.tty {
			return &ops.Problem{What: "Не указан адрес сервера", Do: "claudebox setup <адрес из письма провайдера>"}
		}
		prompt := "Адрес сервера из письма провайдера (например, 203.0.113.10): "
		if cfg.Addr != "" {
			prompt = fmt.Sprintf("Адрес сервера [Enter — %s]: ", strings.TrimSuffix(cfg.Addr, ":22"))
		}
		for addr == "" {
			s, err := t.ReadLine(prompt)
			if err != nil {
				return err
			}
			if s == "" && cfg.Addr != "" {
				s = cfg.Addr
			}
			if _, err := ops.NormalizeAddr(s); err != nil {
				t.Warn("Это не похоже на адрес сервера — скопируй его из письма провайдера (четыре числа через точку).")
				continue
			}
			addr = s
		}
	}
	res, err := a.ops.Setup(ctx, addr, setupUI{uiAdapter{a}})
	if err != nil {
		return err
	}
	t.Println()
	t.Println(t.c(cGreen+cBold, "Готово.") + " Сервер " + strings.TrimSuffix(res.Addr, ":22") + " — рабочее место с Claude Code.")
	if !res.LoggedIn {
		t.Warn("В Claude ещё не вошли: claudebox → «Войти в Claude» (или claudebox login).")
	}
	t.Println("  Меню: " + t.c(cBold, "claudebox") + " — перенести проект, открыть проект, долгая задача, браузер на сервере, проверка.")
	t.Println("  В терминале с сервером: " + t.c(cBold, "ssh claudebox"))
	t.Println(t.c(cDim, "  Журнал установки: "+res.LogPath))
	return nil
}

func (a *app) cmdMove(ctx context.Context, args []string) error {
	t := a.t
	folder, copyFlag, openFlag := "", false, false
	for _, arg := range args {
		switch arg {
		case "--copy":
			copyFlag = true
		case "--open":
			openFlag = true
		default:
			folder = arg
		}
	}
	if folder == "" {
		if !t.tty {
			return &ops.Problem{What: "Не указана папка проекта", Do: "claudebox move <папка>"}
		}
		t.Note("Выбери папку проекта в открывшемся окне…")
		f, err := a.ops.Desktop.PickFolder("Выбери папку проекта, которую перенести на сервер")
		if err != nil {
			return err
		}
		if f == "" {
			t.Note("Отменено — папка не выбрана.")
			return nil
		}
		folder = f
	}
	srv, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	t.Note("Считаю объём и проверяю место на сервере…")
	plan, err := a.ops.PrepareMove(ctx, srv, folder)
	if err != nil {
		return err
	}
	name := plan.Name
	if plan.Exists {
		if copyFlag {
			name = plan.FreeName
		} else if !t.tty {
			return &ops.Problem{
				What: "Проект «" + plan.Name + "» уже есть на сервере — серверный не тронут",
				Do:   "открыть серверный: claudebox open " + quoteArg(plan.Name) + "; положить рядом как «" + plan.FreeName + "»: claudebox move " + quoteArg(folder) + " --copy",
			}
		} else {
			t.Warn("Проект «" + plan.Name + "» уже есть на сервере. Серверный не трогаю.")
			idx, ok, err := t.Choose(nil, []string{
				"Открыть серверный «" + plan.Name + "» в VS Code",
				"Положить рядом как «" + plan.FreeName + "»",
				"Отменить",
			}, 0, "↑↓ — выбрать, Enter — выполнить")
			if err != nil {
				return err
			}
			switch {
			case !ok || idx == 2:
				t.Note("Отменено.")
				return nil
			case idx == 0:
				return a.ops.OpenProject(ctx, srv, plan.Name)
			}
			name = plan.FreeName
		}
	}
	if plan.Free < plan.Need {
		return &ops.NotEnoughSpaceError{Need: plan.Need, Free: plan.Free}
	}
	files := 0
	for _, e := range plan.Pack.Entries {
		if !e.IsDir {
			files++
		}
	}
	t.Note(fmt.Sprintf("Переношу «%s» на сервер: %d файлов, %s.", name, files, ops.FormatBytes(plan.Pack.Bytes)))
	if len(plan.Pack.Skipped) > 0 {
		t.Note("Не переношу то, что пересоберётся само: " + shortList(plan.Pack.Skipped, 6) + ".")
	}
	res, err := a.ops.Move(ctx, srv, plan, name, func(done, total int64) {
		t.Progress("Перенос", done, total, ops.FormatBytes)
	})
	t.Progress("Перенос", plan.Pack.Bytes, plan.Pack.Bytes, ops.FormatBytes)
	if errors.Is(err, ops.ErrNameTaken) {
		return &ops.Problem{What: "Пока шёл перенос, на сервере появился проект «" + name + "» — серверный не тронут", Do: "запусти перенос ещё раз"}
	}
	if err != nil {
		return err
	}
	if len(res.Mismatch) > 0 {
		t.Warn("git status на сервере отличается от компьютерного:\n" + strings.Join(res.Mismatch, "\n"))
	} else if plan.GitBefore != nil {
		t.OK("git status на сервере совпадает с компьютерным")
	}
	t.OK("Проект «" + name + "» теперь на сервере (" + res.Path + "). Копия на компьютере больше не обновляется — работай в серверной.")
	open := openFlag
	if !openFlag && t.tty {
		open = t.Confirm("Открыть в VS Code?", true)
	}
	if open {
		return a.ops.OpenInVSCode(ctx, res.Path)
	}
	if !t.tty {
		t.Note("Открыть в VS Code: claudebox open " + quoteArg(name))
	}
	return nil
}

func shortList(list []string, n int) string {
	if len(list) <= n {
		return strings.Join(list, ", ")
	}
	return strings.Join(list[:n], ", ") + fmt.Sprintf(" и ещё %d", len(list)-n)
}

func quoteArg(s string) string {
	if strings.ContainsAny(s, " '\"$&;()|<>") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// pickProject — проект из аргумента или выбор стрелками.
func (a *app) pickProject(ctx context.Context, srv serverConn, args []string, purpose string) (string, error) {
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		return strings.TrimSpace(args[0]), nil
	}
	names, err := a.ops.Projects(ctx, srv)
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", ops.ErrNoProjects
	}
	if !a.t.tty {
		return "", &ops.Problem{What: "Не указан проект", Do: "проекты на сервере: " + strings.Join(names, ", ")}
	}
	idx, ok, err := a.t.Choose([]string{purpose}, names, 0, "↑↓ — выбрать, Enter — открыть, q — назад")
	if err != nil {
		return "", err
	}
	if !ok {
		return "", nil
	}
	return names[idx], nil
}

func (a *app) cmdOpen(ctx context.Context, args []string) error {
	srv, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	name, err := a.pickProject(ctx, srv, args, "Проекты на сервере:")
	if err != nil || name == "" {
		return err
	}
	if err := a.ops.OpenProject(ctx, srv, name); err != nil {
		return err
	}
	a.t.OK("Открываю «" + name + "» в VS Code, подключённом к серверу.")
	return nil
}

func (a *app) cmdSession(ctx context.Context, args []string) error {
	srv, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	name, err := a.pickProject(ctx, srv, args, "Долгая задача — для какого проекта?")
	if err != nil || name == "" {
		return err
	}
	session, err := a.ops.LongTask(ctx, srv, name)
	if err != nil {
		return err
	}
	t := a.t
	t.OK("Открыл терминал: Claude в сессии «" + session + "» на сервере.")
	t.Note("Закрыл ноутбук или оборвалась связь — Claude продолжает. Повторный выбор вернёт в ту же сессию с тем же разговором.")
	t.Note("В VS Code та же сессия — терминал «Claude — долгая задача» в списке терминалов (стрелка у кнопки «+»).")
	return nil
}

func (a *app) cmdBrowser(ctx context.Context, args []string) error {
	t := a.t
	srv, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	sctx, done := a.sig.Scope(ctx)
	defer done()
	b, err := a.ops.StartBrowser(sctx, srv, uiAdapter{a})
	if err != nil {
		return err
	}
	stop := func() {
		t.Note("Останавливаю браузер на сервере…")
		if err := b.Close(); err != nil {
			t.Warn("Браузер на сервере не остановился: " + err.Error())
		} else {
			t.OK("Браузер на сервере остановлен — память свободна.")
		}
	}
	if err := a.ops.Desktop.OpenURL(b.URL); err != nil {
		t.Warn("Не удалось открыть вкладку — открой в браузере компьютера: " + b.URL)
	}
	t.OK("Браузер сервера открыт во вкладке " + b.URL + ". Сайты видят адрес и страну сервера, входы на сайты сохраняются.")
	if !t.tty {
		t.Note("Браузер открыт; Ctrl+C — закрыть.")
		<-sctx.Done()
		stop()
		return nil
	}
	lineCh := make(chan struct{})
	go func() {
		t.WaitEnter("  Браузер открыт; Enter — закрыть ")
		close(lineCh)
	}()
	select {
	case <-lineCh:
		stop()
		return nil
	case <-sctx.Done():
		// Ctrl+C: браузер останавливается, программа завершается (ожидание
		// Enter уже не отменить).
		t.Println()
		stop()
		t.Restore()
		os.Exit(130)
		return nil
	}
}

func (a *app) cmdLogin(ctx context.Context, args []string) error {
	srv, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	lctx, done := a.sig.Scope(ctx)
	defer done()
	res, err := a.ops.Login(lctx, srv, uiAdapter{a})
	if err != nil {
		if lctx.Err() != nil && ctx.Err() == nil {
			return &ops.Problem{What: "Вход в Claude прерван", Do: "войти можно в любой момент: claudebox login"}
		}
		return err
	}
	a.t.OK("Claude Code на сервере вошёл" + func() string {
		if res.Email != "" {
			return " (" + res.Email + ")"
		}
		return ""
	}() + ". Панель Claude Code в VS Code на сервере пользуется тем же входом.")
	return nil
}

func (a *app) cmdSync(ctx context.Context, args []string) error {
	srv, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	a.t.Note("Переношу настройку Claude с компьютера (на сервере ничего не удаляется)…")
	res, err := a.ops.SyncClaude(ctx, srv)
	if err != nil {
		return &ops.Problem{What: "Настройка Claude не перенесена", Do: "повтори перенос", Detail: err.Error()}
	}
	ops.ReportSync(uiAdapter{a}, res)
	return nil
}

func (a *app) cmdAddComputer(ctx context.Context, args []string) error {
	t := a.t
	line := strings.TrimSpace(strings.Join(args, " "))
	if line == "" {
		if !t.tty {
			return &ops.Problem{What: "Не указана строка с ключом", Do: "claudebox add-computer \"ssh-ed25519 …\""}
		}
		t.Println("  Вставь строку, которую показал claudebox на новом компьютере (начинается с ssh-ed25519):")
		s, err := t.ReadLine("  > ")
		if err != nil {
			return err
		}
		line = s
	}
	srv, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	added, key, err := a.ops.AddComputer(ctx, srv, line)
	if err != nil {
		return err
	}
	comment := ""
	if f := strings.Fields(key); len(f) > 2 {
		comment = " (" + strings.Join(f[2:], " ") + ")"
	}
	if added {
		t.OK("Ключ компьютера" + comment + " добавлен — на новом компьютере установка продолжится сама.")
	} else {
		t.OK("Этот ключ" + comment + " уже был на сервере — ничего не изменено.")
	}
	return nil
}

func (a *app) cmdCheck(ctx context.Context, args []string) error {
	t := a.t
	t.Note("Проверяю…")
	items := a.ops.Check(ctx)
	bad := 0
	for _, it := range items {
		switch {
		case it.OK && !it.Warn:
			t.OK(it.Name + ": " + it.Text)
		case it.OK && it.Warn:
			t.Warn(it.Name + ": " + it.Text)
		default:
			bad++
			t.Println(t.c(cRed, "  ✗ ") + it.Name + ": " + it.Text)
		}
		if it.Fix != "" && (!it.OK || it.Warn) {
			t.Println("    Что сделать: " + it.Fix)
		}
	}
	if bad > 0 {
		return &ops.Problem{What: fmt.Sprintf("Проблем: %d", bad), Do: "сделай то, что написано у каждой, и запусти проверку ещё раз"}
	}
	t.Println()
	t.OK("Всё в порядке.")
	return nil
}
