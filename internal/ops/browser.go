package ops

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"claudebox/internal/server"
)

// BrowserPort — порт браузера на петле сервера (не 3000: он у приложений ученика).
const BrowserPort = 47300

// localBrowserPort — порт вкладки на компьютере: постоянный, чтобы вкладка
// помнила свои настройки; занят — берётся любой свободный.
const localBrowserPort = 47300

// Tunnel — туннель SSH с порта на петле компьютера к порту на петле сервера.
type Tunnel struct {
	ln     net.Listener
	wg     sync.WaitGroup
	cancel context.CancelFunc
}

// OpenTunnel открывает туннель к remote (адрес на стороне сервера).
func OpenTunnel(ctx context.Context, srv server.Server, remote string, preferPort int) (*Tunnel, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferPort))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
	}
	tctx, cancel := context.WithCancel(ctx)
	t := &Tunnel{ln: ln, cancel: cancel}
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				rc, err := srv.Dial(tctx, remote)
				if err != nil {
					c.Close()
					return
				}
				pipe(c, rc)
			}()
		}
	}()
	return t, nil
}

func pipe(a, b net.Conn) {
	var once sync.Once
	closeBoth := func() { a.Close(); b.Close() }
	go func() { io.Copy(a, b); once.Do(closeBoth) }()
	io.Copy(b, a)
	once.Do(closeBoth)
}

// URL — адрес вкладки на компьютере.
func (t *Tunnel) URL() string {
	return "http://" + t.ln.Addr().String() + "/"
}

// Close закрывает туннель.
func (t *Tunnel) Close() {
	t.cancel()
	t.ln.Close()
	t.wg.Wait()
}

// BrowserSession — браузер на сервере, открытый во вкладке компьютера.
type BrowserSession struct {
	URL    string
	srv    server.Server
	tunnel *Tunnel
	once   sync.Once
}

// StartBrowser запускает браузер на сервере (или переиспользует уже
// работающий) и открывает к нему туннель. Вкладку открывает вызывающий.
func (o *Ops) StartBrowser(ctx context.Context, srv server.Server, ui UI) (*BrowserSession, error) {
	if err := ensureHelpers(ctx, srv); err != nil {
		return nil, err
	}
	ui.Note("Запускаю браузер на сервере…")
	if out, err := server.Output(ctx, srv, `"$HOME/.claudebox/bin/claudebox-browser" ensure `+server.Quote(o.serverTZ(ctx, srv))); err != nil {
		return nil, browserProblem(out, err)
	}
	if out, err := server.Output(ctx, srv, `"$HOME/.claudebox/bin/claudebox-browser" start`); err != nil {
		return nil, browserProblem(out, err)
	}
	t, err := OpenTunnel(ctx, srv, fmt.Sprintf("127.0.0.1:%d", BrowserPort), localBrowserPort)
	if err != nil {
		_ = stopBrowser(srv)
		return nil, problem("Не удалось открыть туннель к браузеру на сервере", "повтори; если не выйдет — перезапусти компьютер", err)
	}
	return &BrowserSession{URL: t.URL(), srv: srv, tunnel: t}, nil
}

func browserProblem(out string, err error) error {
	detail := strings.TrimSpace(out + "\n" + err.Error())
	if strings.Contains(detail, "permission denied") && strings.Contains(detail, "docker") {
		return &Problem{What: "Пользователь dev на сервере не может запускать Docker", Do: "запусти claudebox setup ещё раз", Detail: detail}
	}
	return &Problem{What: "Браузер на сервере не запустился", Do: "повтори; если не выйдет — claudebox check покажет, что не так", Detail: detail}
}

// Close закрывает туннель и останавливает браузер на сервере — его процессы
// больше не занимают память.
func (b *BrowserSession) Close() error {
	var err error
	b.once.Do(func() {
		b.tunnel.Close()
		err = stopBrowser(b.srv)
	})
	return err
}

func stopBrowser(srv server.Server) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err := server.Output(ctx, srv, `"$HOME/.claudebox/bin/claudebox-browser" stop`)
	return err
}
