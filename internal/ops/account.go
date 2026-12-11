package ops

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"claudebox/internal/config"
	"claudebox/internal/server"
	"claudebox/internal/sshkeys"
)

// AccountSteps — шаги режима «Создание аккаунта» (только браузер на сервере).
var AccountSteps = []string{"Ключ", "Сервер", "Браузер"}

const (
	defaultBrowserImage = "lscr.io/linuxserver/chromium:latest"
	browserMinMemMB     = 1800 // «2 ГБ» у провайдера — около 1,9 ГБ в системе
	browserMinDiskGB    = 10
)

// BrowserServer — подключённый сервер, готовый запускать браузер в режиме
// «Создание аккаунта» (без полного развертывания).
type BrowserServer struct {
	Addr    string
	LogPath string // заполнен, если на сервере выполнялась настройка
	Reused  bool   // сервер уже был готов: ничего дополнительно не скачивалось
	srv     server.Server
}

// Close закрывает SSH-соединение с сервером.
func (bs *BrowserServer) Close() error {
	if bs == nil || bs.srv == nil {
		return nil
	}
	return bs.srv.Close()
}

func browserImage() string {
	if v := strings.TrimSpace(os.Getenv("CLAUDEBOX_BROWSER_IMAGE")); v != "" {
		return v
	}
	return defaultBrowserImage
}

// browserServerReady — сервер уже готов запускать браузер без скачивания и
// настройки от root: вошли как dev, Docker работает и образ браузера уже есть.
func browserServerReady(ctx context.Context, conn server.Server) bool {
	if conn.User() != "dev" {
		return false
	}
	cmd := `docker info >/dev/null 2>&1`
	if os.Getenv("CLAUDEBOX_SKIP_BROWSER") != "1" {
		cmd += ` && docker image inspect ` + server.Quote(browserImage()) + ` >/dev/null 2>&1`
	}
	_, err := server.Output(ctx, conn, cmd)
	return err == nil
}

// warnBrowserFacts — мягкие предупреждения по железу для режима одного браузера.
func warnBrowserFacts(ui UI, arg string) {
	f := map[string]int{}
	for _, kv := range strings.Fields(arg) {
		k, v, _ := strings.Cut(kv, "=")
		if n, err := strconv.Atoi(v); err == nil {
			f[k] = n
		}
	}
	if mem, ok := f["mem_mb"]; ok && mem < browserMinMemMB {
		ui.Warn(fmt.Sprintf("На сервере %s памяти — меньше 2 ГБ: браузер в Docker может работать медленно. Настройка продолжается.",
			FormatBytes(int64(mem)<<20)))
	}
	if d, ok := f["disk_gb"]; ok && d < browserMinDiskGB {
		ui.Warn(fmt.Sprintf("Диск сервера %d ГБ — может не хватить места для Docker и браузера.", d))
	}
}

// PrepareBrowserServer готовит сервер только для запуска браузера (без Node.js,
// Claude Code, git, ffmpeg, VS Code и правки ~/.ssh/config). Если браузер уже
// можно запустить на сервере без скачиваний — скрипт настройки не запускается.
func (o *Ops) PrepareBrowserServer(ctx context.Context, addrInput string, ui SetupUI) (*BrowserServer, error) {
	total := len(AccountSteps)

	// --- 1. Ключ --------------------------------------------------------------
	ui.Step(1, total, AccountSteps[0])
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
	ui.Step(2, total, AccountSteps[1])
	addr, err := NormalizeAddr(addrInput)
	if err != nil {
		return nil, problem("Адрес сервера не подходит", "введи адрес из письма провайдера, например 203.0.113.10", err)
	}
	cfg, err := o.Store.Load()
	if err != nil {
		return nil, o.configProblem(err)
	}
	if cfg.Addr != "" && cfg.Addr != addr {
		if !ui.Confirm(fmt.Sprintf("Этот компьютер подключён к серверу %s. Переключить его на %s?", HostOf(cfg.Addr), HostOf(addr))) {
			return nil, &Problem{What: "Отменено: компьютер остаётся подключённым к " + HostOf(cfg.Addr)}
		}
		cfg = config.Config{}
	}
	cfg.Addr = addr
	cfg.KeyPath = key.Path

	conn, primary, err := o.connectForSetupCmd(ctx, addr, key, &cfg, ui, "account")
	if err != nil {
		return nil, err
	}
	closeOnErr := true
	defer func() {
		if closeOnErr {
			conn.Close()
		}
	}()
	if primary {
		cfg.Primary = true
	}
	if err := o.Store.Save(cfg); err != nil {
		return nil, o.configProblem(err)
	}

	// Сервер уже готов к запуску браузера — ничего лишнего не ставим и не качаем.
	if browserServerReady(ctx, conn) {
		ui.Info("Браузер на сервере уже готов — дополнительно ничего не скачиваю")
		closeOnErr = false
		return &BrowserServer{Addr: addr, Reused: true, srv: conn}, nil
	}

	if err := preflight(ctx, conn); err != nil {
		return nil, err
	}
	logPath := o.Store.LogPath("setup.log")
	logf := openLog(o.Store, "setup.log")
	defer logf.Close()

	ui.Note("Проверяю систему и ставлю только нужное для браузера: Docker и образ Chromium. Первый раз — 3–8 минут.")
	home, err := o.runServerScriptMode(ctx, conn, addr, key, ui, logf, true)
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
			"запусти "+Cmd("account")+" ещё раз; если повторится — пришли в чат курса подробности ниже", err)
	}
	conn = dev
	ui.Info("claudebox вошёл на сервер как dev по ключу")

	if err := o.sshKeepalive(ctx, conn, logf); err != nil {
		ui.Warn(err.Error())
	}

	closeOnErr = false
	return &BrowserServer{Addr: addr, LogPath: logPath, srv: conn}, nil
}

// OpenAccountBrowser проверяет доступность Claude (при блокировке предупреждает,
// но всё равно открывает браузер), запускает браузер на сервере, открывает в
// нём страницу входа/регистрации claude.ai и возвращает сессию.
func (o *Ops) OpenAccountBrowser(ctx context.Context, bs *BrowserServer, ui UI) (*BrowserSession, Reach, error) {
	ui.Step(3, len(AccountSteps), AccountSteps[2])
	ui.Note("Проверяю, пускает ли Claude адрес сервера…")
	reach := CheckReach(ctx, bs.srv)
	if ctx.Err() != nil {
		return nil, reach, ctx.Err()
	}
	switch {
	case reach.Blocked != "":
		ui.Warn(reachMessage(reach.Blocked) + ". Браузер всё равно открою — сможешь проверить сам.")
	case !reach.Checked:
		ui.Warn("Не удалось заранее проверить доступ к Anthropic — открываю браузер.")
	case reach.Country != "":
		ui.Info("Claude видит адрес сервера (" + reach.Country + ") и пускает его")
	}

	b, err := o.StartBrowser(ctx, bs.srv, ui)
	if err != nil {
		return nil, reach, err
	}
	if err := openInServerBrowser(ctx, bs.srv, claudeLoginPage); err != nil {
		if ctx.Err() != nil {
			_ = b.Close()
			return nil, reach, ctx.Err()
		}
		ui.Warn("Не удалось открыть claude.ai автоматически — введи в адресной строке браузера: " + claudeLoginPage)
	}
	return b, reach, nil
}
