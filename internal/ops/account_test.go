package ops

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"claudebox/internal/config"
	"claudebox/internal/scripts"
	"claudebox/internal/server"
)

type redirectDialServer struct {
	server.Server
	target string
}

func (r *redirectDialServer) Dial(ctx context.Context, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", r.target)
}

// Если сервер уже готов запускать браузер (dev по ключу, Docker и образ есть),
// PrepareBrowserServer ничего не скачивает, не правит ~/.ssh/config и не
// выставляет SetupDone=true (а если SetupDone уже был true — сохраняет его).
func TestPrepareBrowserServerReusedNoDownload(t *testing.T) {
	for _, wasSetupDone := range []bool{false, true} {
		name := "fresh"
		if wasSetupDone {
			name = "after-full-setup"
		}
		t.Run(name, func(t *testing.T) {
			d := &dialScript{
				key: hostKey(t),
				fn: func(o server.DialOptions, n int) error {
					if o.User == "dev" && o.Signer != nil {
						return nil
					}
					return authFail(true)
				},
				prep: func(l *server.Local) {
					// Docker работает и образ браузера уже есть на сервере.
					os.WriteFile(filepath.Join(l.Bin, "docker"), []byte("#!/bin/bash\nexit 0\n"), 0o755)
				},
			}
			o, _ := setupEnv(t, d)
			if err := o.Store.Save(config.Config{Addr: "203.0.113.10:22", SetupDone: wasSetupDone}); err != nil {
				t.Fatal(err)
			}
			ui := &recUI{}
			bs, err := o.PrepareBrowserServer(context.Background(), "203.0.113.10", ui)
			if err != nil {
				t.Fatalf("PrepareBrowserServer: %v", err)
			}
			defer bs.Close()

			if !bs.Reused {
				t.Fatalf("ждали Reused=true (сервер уже готов)")
			}
			if bs.LogPath != "" {
				t.Errorf("при Reused не должен писаться журнал: %q", bs.LogPath)
			}
			if ui.asked != 0 {
				t.Errorf("спросили пароль %d раз", ui.asked)
			}
			if exists(filepath.Join(o.SSHDir, "config")) {
				t.Error("режим создания аккаунта не должен трогать ~/.ssh/config")
			}
			cfg, err := o.Store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.SetupDone != wasSetupDone {
				t.Errorf("SetupDone=%v, ждали %v", cfg.SetupDone, wasSetupDone)
			}
			if !strings.Contains(ui.text(), "дополнительно ничего не скачиваю") {
				t.Errorf("нет сообщения об отсутствии скачивания:\n%s", ui.text())
			}
		})
	}
}

// Переключение на другой сервер в режиме «Создание аккаунта» требует
// подтверждения и сбрасывает SetupDone от прежнего сервера.
func TestPrepareBrowserServerSwitchesServerResetsSetupDone(t *testing.T) {
	d := &dialScript{
		key: hostKey(t),
		fn: func(o server.DialOptions, n int) error {
			if o.User == "dev" && o.Signer != nil {
				return nil
			}
			return authFail(true)
		},
		prep: func(l *server.Local) {
			os.WriteFile(filepath.Join(l.Bin, "docker"), []byte("#!/bin/bash\nexit 0\n"), 0o755)
		},
	}
	o, _ := setupEnv(t, d)
	if err := o.Store.Save(config.Config{Addr: "198.51.100.1:22", SetupDone: true}); err != nil {
		t.Fatal(err)
	}

	// Отказ — остаёмся на прежнем сервере.
	if _, err := o.PrepareBrowserServer(context.Background(), "203.0.113.10", &recUI{confirm: false}); err == nil {
		t.Fatal("ждали отмену при отказе переключить сервер")
	}
	cfg, _ := o.Store.Load()
	if cfg.Addr != "198.51.100.1:22" || !cfg.SetupDone {
		t.Fatalf("после отказа настройки изменились: %+v", cfg)
	}

	// Согласие — переключаемся на новый сервер, SetupDone сброшен.
	bs, err := o.PrepareBrowserServer(context.Background(), "203.0.113.10", &recUI{confirm: true})
	if err != nil {
		t.Fatalf("после согласия: %v", err)
	}
	defer bs.Close()
	cfg, _ = o.Store.Load()
	if cfg.Addr != "203.0.113.10:22" || cfg.SetupDone {
		t.Fatalf("после переключения: %+v", cfg)
	}
}

// Предупреждения по железу для режима одного браузера: 2 ГБ / 1 ядро / 15 ГБ —
// без предупреждений; меньше 2 ГБ или меньше 10 ГБ — мягкое предупреждение без
// требований про VS Code и 8 ядер.
func TestWarnBrowserFacts(t *testing.T) {
	okUI := &recUI{}
	warnBrowserFacts(okUI, "os=ubuntu-24.04 arch=x86_64 mem_mb=2048 cpus=1 disk_gb=15")
	if okUI.text() != "" {
		t.Fatalf("лишнее предупреждение для 2 ГБ/15 ГБ:\n%s", okUI.text())
	}

	lowUI := &recUI{}
	warnBrowserFacts(lowUI, "os=ubuntu-24.04 arch=x86_64 mem_mb=1024 cpus=1 disk_gb=8")
	got := lowUI.text()
	if !strings.Contains(got, "меньше 2 ГБ") || !strings.Contains(got, "8 ГБ") {
		t.Fatalf("ждали предупреждения про память и диск:\n%s", got)
	}
	if strings.Contains(got, "VS Code") || strings.Contains(got, "8 ядер") {
		t.Fatalf("не должно быть требований полного развертывания:\n%s", got)
	}
}

// OpenAccountBrowser проверяет доступность Claude (при блокировке предупреждает,
// но браузер всё равно открывает), открывает claude.ai/login, держит локальную
// ссылку, а при Close закрывает туннель и останавливает браузер на сервере.
func TestOpenAccountBrowserOpensClaudeAndStopsOnClose(t *testing.T) {
	for _, tc := range []struct {
		name       string
		curlScript string
		wantWarn   string
		wantInfo   string
		wantLoc    string
	}{
		{
			name: "allowed",
			curlScript: `case "$*" in
  *api.anthropic.com*) printf '{"error":{"type":"authentication_error"}}\n401' ;;
  *cdn-cgi/trace*) printf 'loc=DE\n' ;;
esac`,
			wantInfo: "Claude видит адрес сервера (DE)",
			wantLoc:  "DE",
		},
		{
			name: "blocked-still-opens",
			curlScript: `case "$*" in
  *api.anthropic.com*) printf '{"error":{"type":"forbidden"}}\n403' ;;
  *cdn-cgi/trace*) printf 'loc=RU\n' ;;
esac`,
			wantWarn: "Браузер всё равно открою",
			wantLoc:  "RU",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t)
			// Поднимаем «браузер сервера» на временном локальном сервере и
			// подменяем helper claudebox-browser, чтобы отследить start/open/stop.
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			}))
			defer backend.Close()
			bu, _ := url.Parse(backend.URL)

			logFile := filepath.Join(e.srv.Home, "browser.log")
			write(t, filepath.Join(e.srv.Home, ".claudebox", "helpers.sum"), scripts.HelpersSum()+"\n")
			write(t, filepath.Join(e.srv.Home, ".claudebox", "bin", "claudebox-browser"), "#!/bin/bash\necho \"$*\" >> "+server.Quote(logFile)+"\n")
			os.Chmod(filepath.Join(e.srv.Home, ".claudebox", "bin", "claudebox-browser"), 0o755)
			fakeBin(t, e.srv, "curl", tc.curlScript)

			// Перенаправляем Dial(127.0.0.1:47300) на тестовый backend.
			dialSrv := &redirectDialServer{Server: e.srv, target: bu.Host}
			ui := &recUI{}
			bs := &BrowserServer{Addr: "203.0.113.10:22", srv: dialSrv}

			b, reach, err := e.ops.OpenAccountBrowser(context.Background(), bs, ui)
			if err != nil {
				t.Fatalf("OpenAccountBrowser: %v", err)
			}
			if reach.Country != tc.wantLoc {
				t.Errorf("страна %q, ждали %q", reach.Country, tc.wantLoc)
			}
			if tc.wantWarn != "" && !strings.Contains(ui.text(), tc.wantWarn) {
				t.Errorf("ждали предупреждение %q:\n%s", tc.wantWarn, ui.text())
			}
			if tc.wantInfo != "" && !strings.Contains(ui.text(), tc.wantInfo) {
				t.Errorf("ждали сообщение %q:\n%s", tc.wantInfo, ui.text())
			}

			// Пока процесс жив, локальная ссылка отвечает.
			resp, err := http.Get(b.URL)
			if err != nil {
				t.Fatalf("локальная ссылка не отвечает: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("код ответа %d", resp.StatusCode)
			}

			// Остановка процесса закрывает туннель (ссылка перестаёт отвечать) и
			// вызывает stop браузера на сервере.
			if err := b.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if resp, err := http.Get(b.URL); err == nil {
				resp.Body.Close()
				t.Fatal("после остановки локальная ссылка всё ещё отвечает")
			}

			calls := read(t, logFile)
			if !strings.Contains(calls, "start") ||
				!strings.Contains(calls, "open "+url.QueryEscape(claudeLoginPage)) ||
				!strings.Contains(calls, "stop") {
				t.Fatalf("вызовы claudebox-browser:\n%s", calls)
			}
		})
	}
}
