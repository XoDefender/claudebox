package ops

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"claudebox/internal/config"
	"claudebox/internal/scripts"
	"claudebox/internal/server"
	"claudebox/internal/sshkeys"

	"golang.org/x/crypto/ssh"
)

// newComputerPoll — как часто новый компьютер пробует войти по ключу, пока
// его добавляют.
var newComputerPoll = 5 * time.Second

// SetupSteps — шаги установки, как их видит ученик.
var SetupSteps = []string{"Ключ", "Сервер", "Claude Code", "Настройка Claude", "Аккаунт Claude", "VS Code"}

// Рекомендации по серверу — для предупреждений.
const (
	RecommendedServer = "рекомендуется 8 ядер (лучше выделенные), 16 ГБ памяти, от 200 ГБ NVMe, Ubuntu 24.04 или 26.04, Европа рядом с Россией"
	minMemMB          = 7400 // «8 ГБ» у провайдера — это около 7,7 ГБ в системе
	minCPUs           = 4
	minDiskGB         = 90
)

// SetupResult — итог установки.
type SetupResult struct {
	Addr        string
	StartResult      // Claude готов? аккаунт, чего не хватает
	LoggedIn    bool // Claude Code на сервере вошёл
	LogPath     string
}

// NormalizeAddr приводит ввод ученика к виду хост:порт.
func NormalizeAddr(in string) (string, error) {
	s := strings.TrimSpace(in)
	s = strings.TrimPrefix(s, "ssh://")
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "", errors.New("адрес сервера пустой")
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("порт %q не подходит", p)
		}
		if !validHost(h) {
			return "", fmt.Errorf("адрес %q не похож на адрес сервера", h)
		}
		return net.JoinHostPort(h, p), nil
	}
	h := strings.Trim(s, "[]")
	if !validHost(h) {
		return "", fmt.Errorf("адрес %q не похож на адрес сервера", in)
	}
	return net.JoinHostPort(h, "22"), nil
}

func validHost(h string) bool {
	if h == "" {
		return false
	}
	if net.ParseIP(h) != nil {
		return true
	}
	for _, r := range h {
		if !(r == '.' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return strings.Contains(h, ".")
}

// AddComputerCommand — команда для уже подключённого компьютера: добавляет
// на сервер ключ нового. Ученик копирует её и вставляет там в терминал.
func AddComputerCommand(pub string) string {
	return "claudebox add-computer '" + pub + "'"
}

// ConsoleCommand — команда для веб-консоли провайдера: дописывает ключ
// нового компьютера в authorized_keys пользователя dev. Короткая: веб-консоли
// не всегда умеют вставлять текст.
func ConsoleCommand(pub string) string {
	return "echo '" + pub + "' >> /home/dev/.ssh/authorized_keys"
}

// Setup — установка и повторная настройка: ключ, сервер, Claude Code,
// настройка Claude, вход в Claude, VS Code. Повторный запуск доделывает
// начатое и ничего не ломает.
func (o *Ops) Setup(ctx context.Context, addrInput string, ui SetupUI) (*SetupResult, error) {
	total := len(SetupSteps)
	res := &SetupResult{LogPath: o.Store.LogPath("setup.log")}
	logf := openLog(o.Store, "setup.log")
	defer logf.Close()

	// --- 1. Ключ --------------------------------------------------------------
	ui.Step(1, total, SetupSteps[0])
	key, created, err := sshkeys.EnsureKey(o.SSHDir, sshkeys.Comment(o.Hostname))
	if err != nil {
		return nil, problem("Не удалось создать ключ claudebox в папке "+o.SSHDir, "проверь, что папка доступна для записи", err)
	}
	if created {
		ui.Info("Создан ключ claudebox: " + key.Path + " (другие ключи не тронуты)")
	} else {
		ui.Info("Ключ claudebox уже есть: " + key.Path)
	}

	// --- 2. Сервер ------------------------------------------------------------
	ui.Step(2, total, SetupSteps[1])
	addr, err := NormalizeAddr(addrInput)
	if err != nil {
		return nil, problem("Адрес сервера не подходит", "введи адрес из письма провайдера, например 203.0.113.10", err)
	}
	res.Addr = addr
	cfg, err := o.Store.Load()
	if err != nil {
		return nil, o.configProblem(err)
	}
	if cfg.Addr != "" && cfg.Addr != addr {
		if !ui.Confirm(fmt.Sprintf("Этот компьютер подключён к серверу %s. Переключить его на %s?", HostOf(cfg.Addr), HostOf(addr))) {
			return nil, &Problem{What: "Настройка отменена: компьютер остаётся подключённым к " + HostOf(cfg.Addr)}
		}
		cfg = config.Config{}
	}
	cfg.Addr = addr
	cfg.KeyPath = key.Path

	conn, primary, err := o.connectForSetup(ctx, addr, key, &cfg, ui)
	if err != nil {
		return nil, err
	}
	defer func() { conn.Close() }()
	if primary {
		cfg.Primary = true
	}
	if err := o.Store.Save(cfg); err != nil {
		return nil, o.configProblem(err)
	}

	if err := preflight(ctx, conn); err != nil {
		return nil, err
	}
	ui.Note("Проверяю систему и ставлю инструменты: Docker, Node.js, git, ffmpeg, Python, tmux. Первый раз — 5–15 минут.")
	home, err := o.runServerScript(ctx, conn, addr, key, ui, logf)
	if err != nil {
		return nil, err
	}
	cfg.Home = home
	_ = o.Store.Save(cfg)

	// Вход как dev по ключу — заново: так dev уже в группе docker.
	conn.Close()
	dev, err := o.DialSSH(ctx, server.DialOptions{Addr: addr, User: "dev", Signer: key.Signer, HostKey: savedHostKey(cfg.HostKey)})
	if err != nil {
		return nil, problem("Не удалось войти на сервер как dev по ключу claudebox",
			"запусти "+Cmd("setup")+" ещё раз; если повторится — пришли в чат курса подробности ниже", err)
	}
	conn = dev
	ui.Info("claudebox вошёл на сервер как dev по ключу")

	if err := o.writeLocalSSH(ctx, conn, &cfg, ui); err != nil {
		return nil, err
	}
	if err := o.sshKeepalive(ctx, conn, logf); err != nil {
		ui.Warn(err.Error())
	}
	o.checkSystemSSH(ctx, ui)

	if err := ensureHelpers(ctx, conn); err != nil {
		return nil, err
	}
	if err := seedClaudeJSON(ctx, conn); err != nil {
		ui.Warn("Не удалось отметить первый запуск Claude: " + err.Error())
	}
	if os.Getenv("CLAUDEBOX_SKIP_BROWSER") == "1" {
		ui.Note("Браузер на сервере не готовлю (CLAUDEBOX_SKIP_BROWSER=1)")
	} else if out, err := server.Output(ctx, conn, browserHelper+` ensure `+server.Quote(o.serverTZ(ctx, conn))); err != nil {
		ui.Warn("Браузер на сервере пока не готов — он создастся при первом открытии. " + strings.TrimSpace(out))
		fmt.Fprintln(logf, "browser ensure:", err)
	} else {
		ui.Info("Браузер на сервере готов (выключен, пока не нужен)")
	}

	// --- 3. Claude Code -------------------------------------------------------
	ui.Step(3, total, SetupSteps[2])
	ver, err := installClaude(ctx, conn, logf)
	if err != nil {
		return nil, problem("Не удалось поставить Claude Code на сервер", "запусти "+Cmd("setup")+" ещё раз — установка продолжится с этого места", err)
	}
	ui.Info("Claude Code " + ver)

	// --- 4. Настройка Claude --------------------------------------------------
	ui.Step(4, total, SetupSteps[3])
	o.setupClaudeConfig(ctx, conn, &cfg, ui)

	// --- 5. Аккаунт Claude ---------------------------------------------------
	// Те же этапы, что у claudebox start, но без ожидания оплаты: установка в
	// подписку не упирается. Подписка уже есть — Claude заработает сразу.
	ui.Step(5, total, SetupSteps[4])
	// Без подписки установка в терминале открывает страницу оплаты и ждёт
	// ответа «оплатил / позже» (SetupUI в cli — PaidUI); без терминала этап
	// кончается сразу.
	sr, err := o.Start(ctx, conn, ui)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		// Остановка этапа установку не прерывает: чего не хватает, скажет финал.
		ui.Warn(err.Error())
	}
	res.StartResult = *sr
	if st := o.authState(ctx, conn); st.LoggedIn {
		res.LoggedIn = true
		if res.Account == "" {
			res.Account = st.Email
		}
	}
	if res.Ready {
		ui.Info("Claude на сервере отвечает" + AccountSuffix(res.Account))
	} else {
		ui.Note("Остальная установка продолжается.")
	}

	// --- 6. VS Code -----------------------------------------------------------
	ui.Step(6, total, SetupSteps[5])
	// Claude работает — окно VS Code откроется в первом проекте (его
	// выбирает вызывающий), а не пустым.
	if _, err := o.SetupVSCode(ctx, conn, ui, !res.Ready); err != nil {
		var p *Problem
		if errors.As(err, &p) {
			ui.Warn(p.Error())
		} else {
			ui.Warn("VS Code: " + err.Error())
		}
	}

	// Свежая копия: этапы аккаунта сами отметили в данных программы, что
	// аккаунт есть и есть ли подписка, — прежняя копия cfg их бы затёрла.
	o.updateConfig(func(c *config.Config) bool {
		c.SetupDone = true
		c.ClaudeAccount = c.ClaudeAccount || res.LoggedIn
		return true
	})
	return res, nil
}

// setupClaudeConfig — шаг «Настройка Claude»: перенос с компьютера только
// при первой настройке сервера с первого компьютера. Второй компьютер и
// повторная настройка серверную настройку не трогают: она может быть новее.
func (o *Ops) setupClaudeConfig(ctx context.Context, conn server.Server, cfg *config.Config, ui UI) {
	again := " Перенести: " + Cmd("sync-claude") + "."
	switch {
	case !cfg.Primary:
		ui.Info("Второй компьютер свою настройку Claude сам не переносит, чтобы не затереть серверную более старой копией." + again)
	case cfg.ClaudeSynced:
		ui.Info("Настройка Claude уже перенесена при первой настройке — повторная её не трогает, чтобы не затереть более новую на сервере." + again)
	default:
		sr, err := o.SyncClaude(ctx, conn)
		if err != nil {
			ui.Warn("Настройка Claude не перенесена: " + err.Error() + "." + again)
			return
		}
		ReportSync(ui, sr)
		cfg.ClaudeSynced = true
		_ = o.Store.Save(*cfg)
	}
}

// AccountSuffix — « (почта)» после сообщения о входе, если почта известна.
func AccountSuffix(email string) string {
	if email == "" {
		return ""
	}
	return " (" + email + ")"
}

// connectForSetup входит на сервер: сначала по ключу (повторная настройка),
// затем по паролю root. Если сервер пароль не принимает (вход по паролю
// выключил ученик или прежняя версия claudebox) — показываем ключ этого
// компьютера и ждём, пока его добавят. primary — вход по паролю root на
// сервер, который claudebox ещё не настраивал (первый компьютер).
func (o *Ops) connectForSetup(ctx context.Context, addr string, key sshkeys.Key, cfg *config.Config, ui SetupUI) (server.Server, bool, error) {
	return o.connectForSetupCmd(ctx, addr, key, cfg, ui, "setup")
}

func (o *Ops) connectForSetupCmd(ctx context.Context, addr string, key sshkeys.Key, cfg *config.Config, ui SetupUI, cmdName string) (server.Server, bool, error) {
	hostKey := savedHostKey(cfg.HostKey)
	seen := func(k ssh.PublicKey) {
		if hostKey == nil {
			hostKey = k
			cfg.HostKey = sshkeys.FormatKey(k)
		}
	}
	dial := func(user, password string, withKey bool) (server.Server, error) {
		do := server.DialOptions{Addr: addr, User: user, HostKey: hostKey, SeenHostKey: seen}
		if withKey {
			do.Signer = key.Signer
		}
		do.Password = password
		return o.DialSSH(ctx, do)
	}

	// Повторная настройка: dev или root уже пускают по ключу.
	for _, user := range []string{"dev", "root"} {
		srv, err := dial(user, "", true)
		var hk *server.HostKeyChangedError
		if errors.As(err, &hk) {
			// Отпечаток другой: сервер переустановили — или его подменили в
			// сети. Решает ученик; без его «да» ничего не меняется.
			if !ui.Confirm("Отпечаток сервера " + HostOf(addr) + " изменился. Так бывает, если сервер переустановили, — или если его подменили в сети. Ты сам переустанавливал этот сервер?") {
				return nil, false, explainDial(addr, err)
			}
			ui.Info("Забываю старый отпечаток сервера — настраиваю его как новый")
			hostKey = nil
			*cfg = config.Config{Addr: cfg.Addr, KeyPath: cfg.KeyPath}
			srv, err = dial(user, "", true)
		}
		if err == nil {
			ui.Info("Вошёл на сервер " + HostOf(addr) + " по ключу claudebox (" + user + ")")
			return srv, false, nil
		}
		var auth *server.AuthError
		if !errors.As(err, &auth) {
			return nil, false, explainDial(addr, err)
		}
	}

	pw, err := ui.AskPassword(HostOf(addr))
	if err != nil {
		return nil, false, err
	}
	srv, err := dial("root", pw, false)
	if err == nil {
		ui.Info("Вошёл на сервер " + HostOf(addr) + " как root по паролю")
		return srv, !setUpBefore(ctx, srv), nil
	}
	var auth *server.AuthError
	if !errors.As(err, &auth) {
		return nil, false, explainDial(addr, err)
	}
	if auth.PasswordOffered {
		return nil, false, problem("Пароль не подошёл", "проверь пароль root в письме провайдера (его можно сбросить в панели провайдера) и запусти "+Cmd(cmdName)+" ещё раз", err)
	}

	// Сервер пароль не принимает — он уже настроен. Новый компьютер
	// добавляется командой на подключённом компьютере, а если его больше нет, —
	// через веб-консоль провайдера.
	ui.ShowNewComputerKey(AddComputerCommand(key.Public), ConsoleCommand(key.Public))
	// Ожидание прерывается Ctrl+C — с советом, что делать дальше.
	wctx, cancel := ui.Interruptible(ctx)
	defer cancel()
	t := time.NewTicker(newComputerPoll)
	defer t.Stop()
	for {
		select {
		case <-wctx.Done():
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			return nil, false, &Problem{What: "Подключение нового компьютера отменено", Do: "когда ключ будет добавлен, запусти " + Cmd(cmdName) + " ещё раз"}
		case <-t.C:
		}
		srv, err := dial("dev", "", true)
		if err == nil {
			ui.Info("Ключ этого компьютера добавлен — продолжаю")
			return srv, false, nil
		}
		var a *server.AuthError
		if !errors.As(err, &a) {
			var un *server.UnreachableError
			if errors.As(err, &un) {
				continue // связь моргнула — пробуем дальше
			}
			return nil, false, explainDial(addr, err)
		}
	}
}

// setUpBefore — сервер уже настраивал claudebox (у dev есть его помощники):
// значит, это второй компьютер, и настройку Claude он сам не переносит.
func setUpBefore(ctx context.Context, srv server.Server) bool {
	_, err := server.Output(ctx, srv, `d="$(getent passwd dev | cut -d: -f6)" && [ -n "$d" ] && [ -d "$d/.claudebox/bin" ]`)
	return err == nil
}

// OSInfo — система сервера.
type OSInfo struct{ ID, Version, Pretty, Arch string }

// Самые старые поддерживаемые выпуски. Новые проходят без правки списка —
// тот же порог в server-setup.sh.
const (
	minUbuntu = 22
	minDebian = 12
)

// CheckOS — поддерживается ли система сервера: Ubuntu 22.04 и новее или
// Debian 12 и новее на x86_64 или arm64.
func CheckOS(i OSInfo) error {
	if !supportedOS(i.ID, i.Version) {
		name := i.Pretty
		if name == "" {
			name = strings.TrimSpace(i.ID + " " + i.Version)
		}
		return osProblem(name, fmt.Sprintf("ID=%s VERSION_ID=%s PRETTY_NAME=%s", i.ID, i.Version, i.Pretty))
	}
	switch i.Arch {
	case "x86_64", "aarch64", "arm64":
	default:
		return archProblem(i.Arch)
	}
	return nil
}

// supportedOS — Ubuntu или Debian не старше minUbuntu/minDebian (по старшей
// части VERSION_ID: «26.04» → 26, «13» → 13).
func supportedOS(id, version string) bool {
	major, err := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	if err != nil {
		return false
	}
	switch id {
	case "ubuntu":
		return major >= minUbuntu
	case "debian":
		return major >= minDebian
	}
	return false
}

// osProblem — система сервера не поддерживается; на сервере ничего не изменено.
func osProblem(name, detail string) *Problem {
	if name == "" {
		name = "неизвестная система"
	}
	return &Problem{
		What:   "Система сервера не подходит (" + name + ") — переустанови его на Ubuntu 24.04 или 26.04 в панели провайдера",
		Do:     "подходят Ubuntu 22.04 и новее, Debian 12 и новее; на сервере ничего не изменено",
		Detail: detail,
	}
}

// archProblem — процессор сервера не поддерживается.
func archProblem(arch string) *Problem {
	return &Problem{
		What: "Процессор сервера (" + arch + ") не поддерживается — нужен x86_64 или arm64",
		Do:   "выбери у провайдера обычный сервер x86_64; на сервере ничего не изменено",
	}
}

// preflight проверяет систему сервера до любых изменений на нём.
func preflight(ctx context.Context, conn server.Server) error {
	out, err := server.Output(ctx, conn, `if [ -r /etc/os-release ]; then . /etc/os-release; fi
printf 'id=%s\nver=%s\npretty=%s\narch=%s\n' "${ID:-}" "${VERSION_ID:-}" "${PRETTY_NAME:-}" "$(uname -m)"`)
	if err != nil {
		return problem("Не удалось проверить систему сервера", "запусти "+Cmd("setup")+" ещё раз", err)
	}
	f := scanKV(out)
	return CheckOS(OSInfo{ID: f["id"], Version: f["ver"], Pretty: f["pretty"], Arch: f["arch"]})
}

// runServerScript выполняет скрипт настройки сервера от root и показывает
// его ход. Возвращает домашнюю папку dev.
func (o *Ops) runServerScript(ctx context.Context, conn server.Server, addr string, key sshkeys.Key, ui SetupUI, logf *os.File) (string, error) {
	return o.runServerScriptMode(ctx, conn, addr, key, ui, logf, false)
}

func (o *Ops) runServerScriptMode(ctx context.Context, conn server.Server, addr string, key sshkeys.Key, ui SetupUI, logf *os.File, browserOnly bool) (string, error) {
	_, port, _ := net.SplitHostPort(addr)
	env := map[string]string{
		"CLAUDEBOX_PUBKEY":   key.Public,
		"CLAUDEBOX_SSH_PORT": port,
	}
	if browserOnly {
		env["CLAUDEBOX_MODE"] = "browser"
	}
	if img := strings.TrimSpace(os.Getenv("CLAUDEBOX_BROWSER_IMAGE")); img != "" {
		env["CLAUDEBOX_BROWSER_IMAGE"] = img
	}
	if os.Getenv("CLAUDEBOX_SKIP_BROWSER") == "1" {
		env["CLAUDEBOX_SKIP_BROWSER"] = "1"
	}
	var home, unsupported, unsupportedArch string
	stepNotes := map[string]string{
		"packages":        "ставлю пакеты системы",
		"docker":          "ставлю Docker",
		"node":            "ставлю Node.js",
		"swap":            "проверяю подкачку",
		"user":            "завожу пользователя dev",
		"docker-loopback": "закрываю порты контейнеров от интернета",
		"firewall":        "настраиваю файрвол",
		"browser-image":   "скачиваю браузер для сервера (около 1–2 ГБ)",
		"wait-previous":   "на сервере ещё идёт прежняя настройка — жду её",
	}
	if browserOnly {
		stepNotes["packages"] = "проверяю базовые пакеты"
	}
	ev := &events{
		log: func(l string) { fmt.Fprintln(logf, l) },
		on: func(name, arg string) {
			fmt.Fprintln(logf, "@@"+name, arg)
			switch name {
			case "unsupported-os":
				unsupported = arg
			case "unsupported-arch":
				unsupportedArch = arg
			case "facts":
				if browserOnly {
					warnBrowserFacts(ui, arg)
				} else {
					warnFacts(ui, arg)
				}
			case "step":
				if n, ok := stepNotes[arg]; ok {
					ui.Note(n)
				}
			case "keep-open":
				f := strings.Fields(arg)
				if len(f) >= 2 {
					what := f[1] + "/" + f[0]
					if len(f) >= 3 && f[2] != "-" {
						what = f[2] + " (" + what + ")"
					}
					ui.Info("на сервере уже работает " + what + " — оставляю открытым")
				}
			case "docker-kept":
				ui.Info(KeptContainerNote(arg))
			case "warn":
				if v, ok := strings.CutPrefix(arg, "docker-old "); ok {
					ui.Warn("На сервере Docker " + v + " — он закрывает от интернета только порты контейнеров в сети по умолчанию, а порты в своих сетях (docker compose) публикует для всех. " +
						"Указывай адрес явно (ports: \"127.0.0.1:5432:5432\") или обнови Docker до 24 и новее и запусти " + Cmd("setup") + " ещё раз.")
					return
				}
				switch arg {
				case "swap-unavailable":
					ui.Warn("подкачку на этом сервере включить нельзя — работаю без неё")
				case "docker-daemon-json-invalid":
					ui.Warn("/etc/docker/daemon.json на сервере не разбирается — порты Docker не закрыты от интернета; исправь файл и запусти " + Cmd("setup") + " ещё раз")
				}
			case "home":
				home = strings.TrimSpace(arg)
			}
		},
	}
	err := runDetachedRoot(ctx, conn, scripts.ServerSetup, env, ev)
	// Скрипт проверяет систему ещё раз сам (preflight мог не увидеть её
	// целиком): тот же отказ, те же слова.
	if unsupported != "" {
		return "", osProblem(unsupported, unsupported)
	}
	if unsupportedArch != "" {
		return "", archProblem(unsupportedArch)
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &Problem{
			What:   "Настройка сервера оборвалась",
			Do:     "запусти ту же команду ещё раз — она доделает начатое. Журнал: " + o.Store.LogPath("setup.log"),
			Detail: strings.TrimSpace(ev.Tail(15) + "\n" + err.Error()),
		}
	}
	if home == "" {
		home = "/home/dev"
	}
	return home, nil
}

// KeptContainerNote — что сказать о контейнере ученика, который публиковал
// порты наружу до установки: он остаётся открытым, а при пересоздании адрес
// 0.0.0.0 надо указать явно (иначе порты уйдут на петлю сервера).
// arg — «/имя|порт:порт/протокол,…|файл compose» из server-setup.sh.
func KeptContainerNote(arg string) string {
	parts := strings.SplitN(arg, "|", 3)
	for len(parts) < 3 {
		parts = append(parts, "")
	}
	name := strings.TrimPrefix(strings.TrimSpace(parts[0]), "/")
	var ports []string
	for _, p := range strings.Split(parts[1], ",") {
		if p = strings.TrimSpace(p); p != "" {
			ports = append(ports, "0.0.0.0:"+p)
		}
	}
	file := strings.TrimSpace(parts[2])
	if file == "<no value>" {
		file = ""
	}
	msg := "контейнер " + name + " уже публиковал порты наружу — оставляю открытым"
	if len(ports) == 0 {
		return msg
	}
	msg += ". Если пересоздашь его, укажи адрес явно: " + strings.Join(ports, ", ")
	if file != "" {
		msg += " (в " + file + " — ports: \"" + ports[0] + "\")"
	} else {
		msg += " (docker run -p " + ports[0] + ")"
	}
	return msg
}

// warnFacts — предупреждения о слабом сервере; установка идёт дальше.
func warnFacts(ui UI, arg string) {
	f := map[string]int{}
	for _, kv := range strings.Fields(arg) {
		k, v, _ := strings.Cut(kv, "=")
		if n, err := strconv.Atoi(v); err == nil {
			f[k] = n
		}
	}
	if mem, ok := f["mem_mb"]; ok && mem < minMemMB {
		ui.Warn(fmt.Sprintf("На сервере %s памяти — меньше 8 ГБ: Claude, VS Code и Docker будут тесниться. %s. Установка продолжается.",
			FormatBytes(int64(mem)<<20), capitalize(RecommendedServer)))
	}
	if c, ok := f["cpus"]; ok && c < minCPUs {
		ui.Warn(fmt.Sprintf("На сервере %d ядра — сборки и рендер будут медленными (%s).", c, RecommendedServer))
	}
	if d, ok := f["disk_gb"]; ok && d < minDiskGB {
		ui.Warn(fmt.Sprintf("Диск сервера %d ГБ — мало для нескольких проектов и Docker (%s).", d, RecommendedServer))
	}
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// envAssignments — «имя=значение» для bash, по порядку имён.
func envAssignments(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+server.Quote(env[k]))
	}
	return out
}

// runAsRoot выполняет скрипт от root: напрямую, если вошли как root, иначе
// через sudo (у dev он без пароля).
func runAsRoot(ctx context.Context, conn server.Server, script string, env map[string]string, ev *events) error {
	cmd := strings.TrimSpace(strings.Join(envAssignments(env), " ") + " bash -s")
	if conn.User() != "root" {
		cmd = "sudo -n env " + cmd
	}
	err := conn.Run(ctx, cmd, strings.NewReader(script), ev, ev)
	ev.Flush()
	return err
}

// runDetachedRoot выполняет скрипт настройки от root отдельно от сеанса SSH
// (run-detached.sh): обрыв связи не прерывает установку пакетов на середине.
func runDetachedRoot(ctx context.Context, conn server.Server, script string, env map[string]string, ev *events) error {
	exports := envAssignments(env)
	for i := range exports {
		exports[i] = "export " + exports[i]
	}
	runner := "CLAUDEBOX_ENV=" + server.Quote(strings.Join(exports, "\n")) + " bash -c " + server.Quote(scripts.RunDetached)
	if conn.User() != "root" {
		runner = "sudo -n env " + runner
	}
	err := conn.Run(ctx, runner, strings.NewReader(script), ev, ev)
	ev.Flush()
	return err
}

// writeLocalSSH записывает отпечатки сервера в known_hosts и блок claudebox
// в ~/.ssh/config — чтобы ssh claudebox и VS Code не спрашивали отпечаток.
func (o *Ops) writeLocalSSH(ctx context.Context, conn server.Server, cfg *config.Config, ui UI) error {
	out, _ := server.Output(ctx, conn, `cat /etc/ssh/ssh_host_*_key.pub 2>/dev/null || true`)
	keys := sshkeys.ParseHostKeys(out)
	if known := savedHostKey(cfg.HostKey); known != nil {
		found := false
		for _, k := range keys {
			if string(k.Marshal()) == string(known.Marshal()) {
				found = true
			}
		}
		if !found {
			keys = append([]ssh.PublicKey{known}, keys...)
		}
	}
	if _, err := sshkeys.WriteKnownHosts(o.SSHDir, keys); err != nil {
		return problem("Не удалось записать отпечаток сервера в known_hosts", "проверь, что папка "+o.SSHDir+" доступна для записи", err)
	}
	bak, err := sshkeys.WriteSSHConfig(sshkeys.HostEntry{Addr: cfg.Addr, KeyPath: cfg.KeyPath, SSHDir: o.SSHDir})
	if err != nil {
		return problem("Не удалось записать ~/.ssh/config", "проверь, что папка "+o.SSHDir+" доступна для записи", err)
	}
	msg := "Записал вход «ssh claudebox» в ~/.ssh/config"
	if bak != "" {
		msg += " (прежний файл сохранён: " + bak + ")"
	}
	ui.Info(msg)
	return nil
}

// sshKeepalive настраивает sshd закрывать брошенные соединения. Вход root и
// вход по паролю не трогает.
func (o *Ops) sshKeepalive(ctx context.Context, conn server.Server, logf *os.File) error {
	done := false
	ev := &events{
		log: func(l string) { fmt.Fprintln(logf, l) },
		on: func(name, arg string) {
			fmt.Fprintln(logf, "@@"+name, arg)
			if name == "keepalive" {
				done = true
			}
		},
	}
	err := runAsRoot(ctx, conn, scripts.SSHKeepalive, nil, ev)
	if err != nil || !done {
		return &Problem{
			What:   "Не удалось настроить SSH на сервере закрывать брошенные соединения — туннель к браузеру может держаться дольше",
			Do:     "работать можно; чтобы поправить — запусти " + Cmd("setup") + " ещё раз",
			Detail: strings.TrimSpace(ev.Tail(10) + "\n" + fmt.Sprint(err)),
		}
	}
	return nil
}

// checkSystemSSH проверяет, что системный ssh входит как «ssh claudebox»: им
// пользуются VS Code и терминал долгой задачи.
func (o *Ops) checkSystemSSH(ctx context.Context, ui UI) {
	if err := o.SystemSSHWorks(ctx); err != nil {
		var p *Problem
		if errors.As(err, &p) {
			ui.Warn(p.Error())
			return
		}
		ui.Warn(err.Error())
		return
	}
	ui.Info("ssh claudebox входит на сервер без пароля")
}

// errNoSSH — на компьютере нет системного OpenSSH.
var errNoSSH = &Problem{
	What: "На компьютере нет программы ssh (клиента OpenSSH) — без неё VS Code и долгая задача не подключатся",
	Do:   "на Windows: Параметры → Система → Дополнительные компоненты → Добавить компонент → «Клиент OpenSSH», затем снова " + Cmd("setup"),
}

// SystemSSHWorks — системный OpenSSH входит на сервер как «ssh claudebox».
func (o *Ops) SystemSSHWorks(ctx context.Context) error {
	if o.Desktop == nil {
		return nil
	}
	ssh, ok := o.Desktop.SSHClient()
	if !ok {
		return errNoSSH
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, ssh, "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", sshkeys.Alias, "true")
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return &Problem{
			What:   "Команда «ssh claudebox» на компьютере не входит на сервер",
			Do:     "запусти " + Cmd("setup") + " — он перепишет вход и ключ; если не поможет, пришли подробности ниже в чат курса",
			Detail: strings.TrimSpace(string(out)) + "\n" + err.Error(),
		}
	}
	return nil
}

// installClaude ставит Claude Code официальным установщиком от имени dev,
// если его ещё нет. Возвращает версию.
func installClaude(ctx context.Context, conn server.Server, logf *os.File) (string, error) {
	ver, err := server.Output(ctx, conn, `PATH="$HOME/.local/bin:$PATH" claude --version 2>/dev/null | head -1`)
	if err == nil && strings.TrimSpace(ver) != "" {
		return strings.TrimSpace(ver), nil
	}
	ev := &events{log: func(l string) { fmt.Fprintln(logf, l) }}
	err = conn.Run(ctx, `set -o pipefail; curl -fsSL https://claude.ai/install.sh | bash`, nil, ev, ev)
	ev.Flush()
	if err != nil {
		// Запасной путь — пакет npm в ~/.local (Node.js уже стоит).
		fmt.Fprintln(logf, "официальный установщик:", err, "— пробую npm")
		err2 := conn.Run(ctx, `npm install -g --prefix "$HOME/.local" @anthropic-ai/claude-code`, nil, ev, ev)
		ev.Flush()
		if err2 != nil {
			return "", fmt.Errorf("%v; npm: %v\n%s", err, err2, ev.Tail(10))
		}
	}
	ver, err = server.Output(ctx, conn, `PATH="$HOME/.local/bin:$PATH" claude --version 2>/dev/null | head -1`)
	if err != nil || strings.TrimSpace(ver) == "" {
		return "", fmt.Errorf("после установки claude не запускается: %v\n%s", err, ev.Tail(10))
	}
	return strings.TrimSpace(ver), nil
}

// seedClaudeJSON отмечает в ~/.claude.json, что первый запуск пройден, чтобы
// Claude в долгой задаче не спрашивал тему оформления. Остальное не трогается.
func seedClaudeJSON(ctx context.Context, conn server.Server) error {
	script := `f="$HOME/.claude.json"
if [ ! -s "$f" ]; then
	printf '{\n  "hasCompletedOnboarding": true,\n  "theme": "dark"\n}\n' > "$f"
	exit 0
fi
command -v python3 >/dev/null 2>&1 || exit 0
python3 - "$f" <<'PY'
import json, os, sys
p = sys.argv[1]
try:
    with open(p) as fh:
        d = json.load(fh)
except Exception:
    sys.exit(0)
if d.get("hasCompletedOnboarding") and d.get("theme"):
    sys.exit(0)
d.setdefault("hasCompletedOnboarding", True)
d.setdefault("theme", "dark")
with open(p + ".claudebox-tmp", "w") as fh:
    json.dump(d, fh, indent=2)
os.replace(p + ".claudebox-tmp", p)
PY`
	_, err := server.Output(ctx, conn, script)
	return err
}

// openLog открывает журнал с техническими подробностями.
func openLog(store config.Store, name string) *os.File {
	_ = os.MkdirAll(store.Dir, 0o700)
	f, err := os.Create(store.LogPath(name))
	if err != nil {
		f, _ = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	}
	fmt.Fprintf(f, "claudebox %s %s\n", name, time.Now().Format(time.RFC3339))
	return f
}
