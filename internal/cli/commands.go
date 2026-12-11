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

// uiAdapter — ход операций в терминал.
type uiAdapter struct{ a *app }

func (u uiAdapter) Step(n, total int, title string) {
	u.a.t.Println()
	u.a.t.Println(u.a.t.c(cBold, fmt.Sprintf("[%d/%d] %s", n, total, title)))
}
func (u uiAdapter) Info(msg string) { u.a.t.OK(msg) }

// Confirm — вопрос «да/нет», по умолчанию «нет».
func (u uiAdapter) Confirm(q string) bool { return u.a.t.Confirm(q, false) }

// ConfirmPaid — ученик оформил подписку (Enter — да) — ops.PaidUI: и
// установка, и claudebox start держат страницу оплаты открытой, пока ждут
// ответа. Без терминала — нет.
func (u uiAdapter) ConfirmPaid(q string) bool {
	if !u.a.t.tty {
		return false
	}
	return u.a.t.Confirm(q, true)
}
func (u uiAdapter) Warn(msg string) { u.a.t.Warn(msg) }
func (u uiAdapter) Note(msg string) { u.a.t.Note(msg) }
func (u uiAdapter) Progress(label string, done, total int64) {
	u.a.t.Progress(label, done, total, ops.FormatBytes)
}

// setupUI — вопросы установки и режима создания аккаунта.
type setupUI struct {
	uiAdapter
	cmd string // "setup" или "account" — для подсказок в ошибках
}

func (u setupUI) cmdName() string {
	if u.cmd == "" {
		return "setup"
	}
	return u.cmd
}

func (u setupUI) AskPassword(host string) (string, error) {
	pw, err := u.a.t.ReadPassword("  Пароль root сервера " + host + " из письма провайдера (при вводе не отображается): ")
	if errors.Is(err, ErrNoTTY) {
		return "", &ops.Problem{What: "Пароль root вводит сам ученик", Do: "запусти " + ops.Cmd(u.cmdName()) + " в окне терминала (на Windows — PowerShell) и введи пароль там"}
	}
	if err == nil && pw == "" {
		return "", &ops.Problem{What: "Пароль не введён", Do: "запусти " + ops.Cmd(u.cmdName()) + " ещё раз и введи пароль root из письма провайдера"}
	}
	return pw, err
}

func (u setupUI) ShowNewComputerKey(addCmd, consoleCmd string) {
	t := u.a.t
	t.Println()
	t.Warn("Сервер не принимает пароль: вход по паролю на нём выключен. Ключ этого компьютера надо добавить.")
	t.Println("  Скопируй команду и вставь её в терминал на компьютере, который уже подключён к серверу:")
	t.Println()
	t.Println("     " + t.c(cCyan, addCmd))
	t.Println()
	t.Println(t.c(cDim, "  Подключённого компьютера больше нет — войди в веб-консоль сервера в панели провайдера как root (там пароль работает) и вставь:"))
	t.Println(t.c(cDim, "     "+consoleCmd))
	t.Println()
	t.Note("Жду, пока ключ добавят, — дальше всё продолжится само. Ctrl+C — отменить.")
}

func (u setupUI) Interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	return u.a.sig.Scope(ctx)
}

// resolveAddr берёт адрес сервера из аргументов, CLAUDEBOX_HOST, сохранённых
// настроек или спрашивает в терминале.
func (a *app) resolveAddr(args []string, cmdName string) (string, error) {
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
	cfg, _ := a.ops.Store.Load()
	if addr == "" {
		addr = os.Getenv("CLAUDEBOX_HOST")
	}
	if addr == "" && !t.tty && cfg.Addr != "" {
		addr = cfg.Addr // повторный запуск без терминала — тот же сервер
	}
	if addr == "" {
		if !t.tty {
			return "", &ops.Problem{What: "Не указан адрес сервера", Do: ops.Cmd(cmdName) + " <адрес из письма провайдера>"}
		}
		prompt := "Адрес сервера из письма провайдера (например, 203.0.113.10): "
		if cfg.Addr != "" {
			prompt = fmt.Sprintf("Адрес сервера [Enter — %s]: ", ops.HostOf(cfg.Addr))
		}
		for addr == "" {
			s, err := t.ReadLine(prompt)
			if err != nil {
				return "", err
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
	return addr, nil
}

func (a *app) cmdAccount(ctx context.Context, args []string) error {
	t := a.t
	t.Println(t.c(cBold, "claudebox — создание аккаунта Claude (браузер на сервере)"))
	addr, err := a.resolveAddr(args, "account")
	if err != nil {
		return err
	}
	bs, err := a.ops.PrepareBrowserServer(ctx, addr, setupUI{uiAdapter: uiAdapter{a}, cmd: "account"})
	if err != nil {
		return err
	}
	defer bs.Close()

	sctx, done := a.sig.Scope(ctx)
	defer done()
	b, reach, err := a.ops.OpenAccountBrowser(sctx, bs, uiAdapter{a})
	if err != nil {
		if sctx.Err() != nil && ctx.Err() == nil {
			return &ops.Problem{What: "Запуск браузера прерван", Do: "повторить: " + ops.Cmd("account")}
		}
		return err
	}
	stop := func() {
		t.Note("Останавливаю браузер на сервере…")
		if err := b.Close(); err != nil {
			t.Warn("Браузер на сервере не остановился: " + err.Error())
		} else {
			t.OK("Браузер на сервере остановлен — память свободна, профиль с входом сохранён.")
		}
	}
	if err := a.ops.Desktop.OpenURL(b.URL); err != nil {
		t.Warn("Не удалось открыть вкладку — открой в браузере компьютера: " + b.URL)
	}
	t.Println()
	t.OK("Браузер сервера открыт: " + t.c(cBold, b.URL))
	countryNote := "Сайты видят адрес и страну сервера"
	if reach.Country != "" {
		countryNote = "Сайты видят адрес и страну сервера (" + reach.Country + ")"
	}
	t.Note(countryNote + ". Во вкладке открыт claude.ai (" + ops.CourseGuideNote("как зарегистрироваться и оплатить") + ").")
	t.Note("Когда остановишь программу, ссылка перестанет отвечать, а браузер на сервере остановится.")
	if !t.tty {
		t.Note("Браузер открыт; Ctrl+C — закрыть.")
		<-sctx.Done()
		stop()
	} else {
		keyCh := make(chan struct{})
		go func() {
			t.WaitKey("  Браузер открыт; Enter или Ctrl+C — закрыть ")
			close(keyCh)
		}()
		select {
		case <-keyCh:
		case <-sctx.Done():
			t.Restore()
			t.Println()
		}
		stop()
	}
	t.Println()
	t.Println("  Снова открыть браузер: " + t.c(cBold, ops.Cmd("account")))
	t.Println("  Перейти к полному развертыванию: " + t.c(cBold, ops.Cmd("setup")))
	if bs.LogPath != "" {
		t.Println(t.c(cDim, "  Журнал настройки: "+bs.LogPath))
	}
	return nil
}

func (a *app) cmdSetup(ctx context.Context, args []string) error {
	t := a.t
	t.Println(t.c(cBold, "claudebox — сервер для Claude Code"))
	addr, err := a.resolveAddr(args, "setup")
	if err != nil {
		return err
	}
	res, err := a.ops.Setup(ctx, addr, setupUI{uiAdapter: uiAdapter{a}, cmd: "setup"})
	if err != nil {
		return err
	}
	t.Println()
	// «Готово» — только когда Claude на сервере ответил. На сервер ученик не
	// заходит, поэтому про ssh здесь ни слова.
	if res.Ready {
		t.Println(t.c(cGreen+cBold, "Готово.") + " Сервер " + ops.HostOf(res.Addr) + " — рабочее место с Claude Code; Claude отвечает" + ops.AccountSuffix(res.Account) + ".")
		t.Println("  Панель Claude Code в VS Code на сервере пользуется тем же входом.")
		// Claude уже работает — сразу к первому проекту; окно VS Code
		// откроется в нём. Проект не открылся (отмена, «Не сейчас», нет
		// связи) — окно VS Code, подключённое к серверу, всё равно нужно.
		opened := false
		if srv, err := a.ops.Connect(ctx); err == nil {
			opened, err = a.firstProject(ctx, srv)
			srv.Close()
			if err != nil {
				a.printErr(err)
			}
		}
		if !opened {
			if err := a.ops.OpenServerWindow(ctx); err != nil {
				a.printErr(err)
			} else {
				t.OK("Открыто окно VS Code, подключённое к серверу.")
			}
		}
	} else {
		// Сервер готов и без подписки — не хватает одного, и одна команда.
		t.Println(t.c(cGreen+cBold, "Сервер "+ops.HostOf(res.Addr)+" готов."))
		a.printMissing(res.Missing)
	}
	t.Println("  Меню: " + t.c(cBold, ops.Cmd("")) + " — перенести проект, открыть проект, долгая задача, браузер на сервере, проверка.")
	t.Println(t.c(cDim, "  Журнал установки: "+res.LogPath))
	return nil
}

func (a *app) cmdMove(ctx context.Context, args []string) error {
	_, err := a.moveProject(ctx, args)
	return err
}

// moveProject переносит проект на сервер; opened — проект открыт в VS Code.
func (a *app) moveProject(ctx context.Context, args []string) (opened bool, err error) {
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
			return false, &ops.Problem{What: "Не указана папка проекта", Do: ops.Cmd("move") + " <папка>"}
		}
		t.Note("Выбери папку проекта в открывшемся окне…")
		f, err := a.ops.Desktop.PickFolder("Выбери папку проекта, которую перенести на сервер")
		if err != nil {
			return false, err
		}
		if f == "" {
			t.Note("Отменено — папка не выбрана.")
			return false, nil
		}
		folder = f
	}
	srv, err := a.ops.Connect(ctx)
	if err != nil {
		return false, err
	}
	defer srv.Close()
	t.Note("Считаю объём и проверяю место на сервере…")
	plan, err := a.ops.PrepareMove(ctx, srv, folder)
	if err != nil {
		return false, err
	}
	name := plan.Name
	if plan.Exists {
		if copyFlag {
			name = plan.FreeName
		} else if !t.tty {
			return false, &ops.Problem{
				What: "Проект «" + plan.Name + "» уже есть на сервере — серверный не тронут",
				Do:   "открыть серверный: " + ops.Cmd("open") + " " + quoteArg(plan.Name) + "; положить рядом как «" + plan.FreeName + "»: " + ops.Cmd("move") + " " + quoteArg(folder) + " --copy",
			}
		} else {
			t.Warn("Проект «" + plan.Name + "» уже есть на сервере. Серверный не трогаю.")
			idx, ok, err := t.Choose(nil, []string{
				"Открыть серверный «" + plan.Name + "» в VS Code",
				"Положить рядом как «" + plan.FreeName + "»",
				"Отменить",
			}, 0, "↑↓ — выбрать, Enter — выполнить")
			if err != nil {
				return false, err
			}
			switch {
			case !ok || idx == 2:
				t.Note("Отменено.")
				return false, nil
			case idx == 0:
				err := a.ops.OpenProject(ctx, srv, plan.Name)
				return err == nil, err
			}
			name = plan.FreeName
		}
	}
	if plan.Free < plan.Need {
		return false, &ops.NotEnoughSpaceError{Need: plan.Need, Free: plan.Free}
	}
	t.Note(fmt.Sprintf("Переношу «%s» на сервер: %d файлов, %s.", name, plan.Pack.Files(), ops.FormatBytes(plan.Pack.Bytes)))
	if len(plan.Pack.Skipped) > 0 {
		t.Note("Не переношу то, что пересоберётся само: " + shortList(plan.Pack.Skipped, 6) + ".")
	}
	res, err := a.ops.Move(ctx, srv, plan, name, func(done, total int64) {
		t.Progress("Перенос", done, total, ops.FormatBytes)
	})
	if errors.Is(err, ops.ErrNameTaken) {
		return false, &ops.Problem{What: "Пока шёл перенос, на сервере появился проект «" + name + "» — серверный не тронут", Do: "запусти перенос ещё раз"}
	}
	if err != nil {
		return false, err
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
		err := a.ops.OpenInVSCode(ctx, res.Path)
		return err == nil, err
	}
	if !t.tty {
		t.Note("Открыть в VS Code: " + ops.Cmd("open") + " " + quoteArg(name))
	}
	return false, nil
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
func (a *app) pickProject(ctx context.Context, srv server.Server, args []string, purpose string) (string, error) {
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
	srv, err := a.ops.Connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	_, err = a.openExisting(ctx, srv, args)
	return err
}

// openExisting открывает проект, который уже на сервере; opened — открыт.
func (a *app) openExisting(ctx context.Context, srv server.Server, args []string) (opened bool, err error) {
	name, err := a.pickProject(ctx, srv, args, "Проекты на сервере:")
	if err != nil || name == "" {
		return false, err
	}
	if err := a.ops.OpenProject(ctx, srv, name); err != nil {
		return false, err
	}
	a.t.OK("Открываю «" + name + "» в VS Code, подключённом к серверу.")
	return true, nil
}

func (a *app) cmdSession(ctx context.Context, args []string) error {
	srv, err := a.ops.Connect(ctx)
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
	srv, err := a.ops.Connect(ctx)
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
	keyCh := make(chan struct{})
	go func() {
		t.WaitKey("  Браузер открыт; Enter или Ctrl+C — закрыть ")
		close(keyCh)
	}()
	select {
	case <-keyCh:
	case <-sctx.Done(): // окно закрывают или программу останавливают
		t.Restore()
		t.Println()
	}
	stop()
	return nil
}

func (a *app) cmdLogin(ctx context.Context, args []string) error {
	srv, err := a.ops.Connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	lctx, done := a.sig.Scope(ctx)
	defer done()
	res, err := a.ops.Login(lctx, srv, uiAdapter{a})
	if err != nil {
		if lctx.Err() != nil && ctx.Err() == nil {
			return &ops.Problem{What: "Вход в Claude прерван", Do: "войти можно в любой момент: " + ops.Cmd("login")}
		}
		return err
	}
	a.t.OK("Claude Code на сервере вошёл" + ops.AccountSuffix(res.Email))
	if err := a.ops.VerifyClaude(ctx, srv, uiAdapter{a}); err != nil {
		return err
	}
	a.t.OK("Claude на сервере отвечает. Панель Claude Code в VS Code на сервере пользуется тем же входом.")
	return nil
}

// startUI — этапы начала работы: вопросы, прерывание Ctrl+C и ожидание
// оплаты подписки (ConfirmPaid — у uiAdapter).
type startUI struct{ uiAdapter }

func (u startUI) Interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	return u.a.sig.Scope(ctx)
}

func (a *app) cmdStart(ctx context.Context, args []string) error {
	srv, err := a.ops.Connect(ctx)
	if err != nil {
		return err
	}
	defer srv.Close()
	res, err := a.ops.Start(ctx, srv, startUI{uiAdapter{a}})
	if err != nil {
		return err
	}
	a.t.Println()
	if !res.Ready {
		a.printMissing(res.Missing)
		return nil
	}
	a.t.Println(a.t.c(cGreen+cBold, "Claude на сервере работает") + ops.AccountSuffix(res.Account) + ".")
	a.t.Println("  Панель Claude Code в VS Code на сервере пользуется тем же входом.")
	_, err = a.firstProject(ctx, srv)
	return err
}

// firstProject — последний этап: проект, в котором Claude получит первую
// задачу. VS Code открывается в нём, а ученик узнаёт, как дать задачу.
// opened — проект открыт в VS Code; иначе (отмена, «Не сейчас», нет
// терминала) строк «Как начать» нет.
func (a *app) firstProject(ctx context.Context, srv server.Server) (opened bool, err error) {
	t := a.t
	later := func() {
		t.Println("  Когда будешь готов: перенести проект — " + t.c(cBold, ops.Cmd("move")) + ", начать или открыть — " + t.c(cBold, ops.Cmd("start")))
	}
	if !t.tty {
		t.Println("  Перенести проект с компьютера: " + ops.Cmd("move") + " <папка> --open; открыть проект на сервере: " + ops.Cmd("open") + " <проект>")
		return false, nil
	}
	names, _ := a.ops.Projects(ctx, srv)
	const (
		optMove = "Перенести проект с компьютера"
		optNew  = "Начать новый проект"
		optOpen = "Открыть проект, который уже на сервере"
		optNot  = "Не сейчас"
	)
	opts := []string{optMove, optNew}
	if len(names) > 0 {
		opts = append(opts, optOpen)
	}
	opts = append(opts, optNot)
	t.Println()
	idx, ok, err := t.Choose([]string{t.c(cBold, "С чего начнём?")}, opts, 0, "↑↓ — выбрать, Enter — выполнить")
	if err != nil {
		return false, err
	}
	choice := optNot
	if ok {
		choice = opts[idx]
	}
	switch choice {
	case optMove:
		opened, err = a.moveProject(ctx, []string{"--open"})
	case optNew:
		var path string
		if path, err = a.newProject(ctx, srv); err == nil && path != "" {
			if err = a.ops.OpenInVSCode(ctx, path); err == nil {
				opened = true
				t.OK("Проект заведён на сервере (" + path + ") и открыт в VS Code.")
			}
		}
	case optOpen:
		opened, err = a.openExisting(ctx, srv, nil)
	}
	if err != nil {
		return false, err
	}
	if !opened {
		later()
		return false, nil
	}
	a.printFirstSteps()
	return true, nil
}

// newProject спрашивает имя и заводит пустой проект на сервере.
func (a *app) newProject(ctx context.Context, srv server.Server) (string, error) {
	t := a.t
	for {
		name, err := t.ReadLine("  Как назвать проект (латиницей, например my-site): ")
		if err != nil {
			return "", err
		}
		name = strings.TrimSpace(name)
		if name == "" {
			t.Note("Отменено — имя не введено.")
			return "", nil
		}
		if err := ops.ValidProjectName(name); err != nil {
			t.Warn(err.Error())
			continue
		}
		path, taken, err := a.ops.NewProject(ctx, srv, name)
		if taken {
			t.Warn("Проект «" + name + "» уже есть на сервере — не трогаю его. Выбери другое имя (открыть его: " + ops.Cmd("open") + " " + quoteArg(name) + ").")
			continue
		}
		return path, err
	}
}

// printFirstSteps — три строки о том, как начать работу с Claude.
func (a *app) printFirstSteps() {
	t := a.t
	t.Println()
	t.Println(t.c(cBold, "Как начать:"))
	t.Println("  1. В VS Code открой панель Claude Code — значок Claude в правом верхнем углу окна или на панели слева.")
	t.Println("  2. Напиши Claude задачу обычными словами, например: «Сделай сайт-визитку с моим именем и контактами».")
	t.Println("  3. Задача на часы, а ноутбук хочется закрыть, — запусти её в долгой сессии: " + t.c(cBold, ops.Cmd("session")))
}

// missingText — чего не хватает, чтобы Claude заработал: коротко для
// строки над меню, заголовок и что сделать — для финала (дальше — команда
// claudebox start).
var missingText = map[ops.Missing]struct{ header, title, next, cmd string }{
	ops.MissingAccount:      {"аккаунта Claude нет", "Аккаунт Claude ещё не создан.", "Создай его и оформи подписку Pro или Max в браузере сервера — его откроет команда: ", "start"},
	ops.MissingSubscription: {"аккаунт есть, подписки нет", "Осталось одно: подписка Claude Pro или Max.", "Когда будешь готов оплатить, вставь команду — она откроет страницу оплаты в браузере сервера и дождётся оплаты: ", "start"},
	ops.MissingLogin:        {"аккаунт есть, Claude не вошёл", "Вход Claude Code не завершён.", "Продолжить: ", "start"},
	ops.MissingCheck:        {"Claude вошёл, но не ответил", "Claude Code вошёл, но не ответил на проверочный вопрос — что не так, написано выше.", "Повторить: ", "start"},
	ops.MissingRegion:       {"Claude не пускает адрес сервера", "Claude не пускает адрес этого сервера — входом и подпиской это не лечится.", "Смени локацию сервера в панели провайдера или возьми сервер у другого провайдера (страны, где Claude доступен, — anthropic.com/supported-countries), затем: ", "setup"},
}

// printMissing — чего не хватает, чтобы Claude заработал, и одна команда.
func (a *app) printMissing(m ops.Missing) {
	t := a.t
	txt, ok := missingText[m]
	if !ok {
		txt = missingText[ops.MissingLogin]
	}
	t.Println(t.c(cYell+cBold, txt.title))
	t.Println("  " + txt.next + t.c(cBold, ops.Cmd(txt.cmd)))
}

func (a *app) cmdSync(ctx context.Context, args []string) error {
	srv, err := a.ops.Connect(ctx)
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
			return &ops.Problem{What: "Не указана строка с ключом", Do: ops.Cmd("add-computer") + " \"ssh-ed25519 …\""}
		}
		t.Println("  Вставь команду (или строку ключа), которую показал claudebox на новом компьютере:")
		s, err := t.ReadLine("  > ")
		if err != nil {
			return err
		}
		line = s
	}
	if _, err := ops.ComputerKey(line); err != nil {
		return err
	}
	srv, err := a.ops.Connect(ctx)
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
