package ops

import (
	"bytes"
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
// Он же замечает, открыта ли вкладка: пока вкладка с браузером сервера
// открыта, через туннель идёт постоянное соединение просмотра (WebSocket).
type Tunnel struct {
	ln     net.Listener
	wg     sync.WaitGroup
	cancel context.CancelFunc

	mu     sync.Mutex
	views  int       // открытые соединения просмотра
	viewed bool      // вкладка хоть раз подключалась
	idle   time.Time // с какого момента соединений просмотра нет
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
			t.wg.Add(1)
			go t.forward(tctx, srv, remote, c)
		}
	}()
	return t, nil
}

// forward ведёт одно соединение вкладки к серверу. Начало запроса смотрится,
// чтобы отличить соединение просмотра (WebSocket) от загрузки страницы.
func (t *Tunnel) forward(ctx context.Context, srv server.Server, remote string, c net.Conn) {
	defer t.wg.Done()
	stopC := context.AfterFunc(ctx, func() { c.Close() })
	defer stopC()

	head := make([]byte, 4096)
	n, err := c.Read(head)
	if err != nil {
		c.Close()
		return
	}
	rc, err := srv.Dial(ctx, remote)
	if err != nil {
		c.Close()
		return
	}
	stopRC := context.AfterFunc(ctx, func() { rc.Close() })
	defer stopRC()
	if _, err := rc.Write(head[:n]); err != nil {
		c.Close()
		rc.Close()
		return
	}
	if view := bytes.Contains(bytes.ToLower(head[:n]), []byte("upgrade: websocket")); view {
		t.viewing(+1)
		defer t.viewing(-1)
	}
	pipe(c, rc)
}

func (t *Tunnel) viewing(d int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.views += d
	if d > 0 {
		t.viewed = true
	}
	if t.views == 0 {
		t.idle = time.Now()
	}
}

// Closed — вкладка была открыта, а теперь закрыта не меньше чем after (за
// это время вкладка, которую просто обновили, подключается снова).
func (t *Tunnel) Closed(after time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.viewed && t.views == 0 && time.Since(t.idle) >= after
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
	if out, err := server.Output(ctx, srv, browserHelper+` ensure `+server.Quote(o.serverTZ(ctx, srv))); err != nil {
		return nil, browserProblem(out, err)
	}
	if out, err := server.Output(ctx, srv, browserHelper+` start`); err != nil {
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
		return &Problem{What: "Пользователь dev на сервере не может запускать Docker", Do: "запусти " + Cmd("setup") + " ещё раз", Detail: detail}
	}
	return &Problem{What: "Браузер на сервере не запустился", Do: "повтори; если не выйдет — " + Cmd("check") + " покажет, что не так", Detail: detail}
}

// tabClosedAfter — сколько вкладка с браузером сервера может быть закрыта,
// прежде чем программа решит, что ученик ушёл.
var tabClosedAfter = 90 * time.Second

// TabClosed — ученик закрыл вкладку с браузером сервера.
func (b *BrowserSession) TabClosed() bool {
	return b.tunnel != nil && b.tunnel.Closed(tabClosedAfter)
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
	_, err := server.Output(ctx, srv, browserHelper+` stop`)
	return err
}

// challengeWarnAfter — сколько вкладка claude.ai может стоять на проверке
// Cloudflare, прежде чем ученик получит совет.
var challengeWarnAfter = 30 * time.Second

// waitTabs опрашивает вкладки браузера сервера, пока found их не узнает.
// Ученик закрыл вкладку или не вернулся за wait — остановка «ученик ушёл»: этап stage
// («Вход на claude.ai») не завершён, claudebox start продолжит с него. Если
// claude.ai долго стоит на проверке Cloudflare, ученик получает совет.
func waitTabs(ctx context.Context, srv server.Server, b *BrowserSession, ui UI, stage string, wait time.Duration, found func(tabs []byte) bool) error {
	deadline := time.Now().Add(wait)
	var challengeSince time.Time
	warned := false
	for {
		out, _ := server.Output(ctx, srv, browserHelper+` tabs 2>/dev/null || true`)
		if found([]byte(out)) {
			return nil
		}
		switch {
		case b != nil && b.TabClosed():
			return studentLeft(stage + " не завершён: вкладка с браузером сервера закрыта")
		case !time.Now().Before(deadline):
			return studentLeft(fmt.Sprintf("%s не завершён за %d мин.", stage, int(wait.Minutes())))
		}
		switch {
		case !ChallengeTab([]byte(out)):
			challengeSince = time.Time{}
		case challengeSince.IsZero():
			challengeSince = time.Now()
		case !warned && time.Since(challengeSince) >= challengeWarnAfter:
			warned = true
			ui.Warn("claude.ai показывает этому серверу проверку «вы не робот». Пройди её во вкладке; если она не проходит или повторяется — Claude не пускает адрес этого сервера: выбери другую локацию или провайдера.")
		}
		if err := sleepCtx(ctx, loginPoll); err != nil {
			return err
		}
	}
}
