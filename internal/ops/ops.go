// Package ops — операции claudebox: установка по шагам, перенос проекта,
// перенос настройки Claude, проекты, долгая задача, браузер на сервере, вход
// в Claude, добавление компьютера, проверка. Операции отдают данные, ход и
// ошибки; печатает и спрашивает вызывающий (internal/cli).
package ops

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"claudebox/internal/config"
	"claudebox/internal/desktop"
	"claudebox/internal/pack"
	"claudebox/internal/scripts"
	"claudebox/internal/server"
	"claudebox/internal/sshkeys"

	"golang.org/x/crypto/ssh"
)

// Env — где что лежит на компьютере и чем пользоваться.
type Env struct {
	SSHDir    string // папка SSH пользователя
	ClaudeDir string // папка Claude на компьютере
	Store     config.Store
	Desktop   desktop.Desktop
	Hostname  string
	// DialSSH — вход на сервер; в тестах подменяется.
	DialSSH func(ctx context.Context, o server.DialOptions) (server.Server, error)
}

// Ops — операции claudebox.
type Ops struct {
	Env
	// Connect — подключение к настроенному серверу как dev. По умолчанию —
	// SSH по ключу claudebox с проверкой запомненного отпечатка.
	Connect func(ctx context.Context) (server.Server, error)
	// loginFlow — вход в Claude через браузер сервера (Login); openServerPage —
	// страница в браузере сервера и вкладка на компьютере (closePage её
	// закрывает). Подменяются в тестах этапов claudebox start.
	loginFlow      func(ctx context.Context, srv server.Server, ui UI) (*LoginResult, error)
	openServerPage func(ctx context.Context, srv server.Server, ui UI, page string) (closePage func(), err error)
}

// DefaultEnv — окружение настоящего компьютера.
func DefaultEnv() (Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Env{}, err
	}
	store, err := config.DefaultStore()
	if err != nil {
		return Env{}, err
	}
	host, _ := os.Hostname()
	return Env{
		SSHDir:    filepath.Join(home, ".ssh"),
		ClaudeDir: claudeDir(home),
		Store:     store,
		Desktop:   desktop.New(),
		Hostname:  host,
		DialSSH: func(ctx context.Context, o server.DialOptions) (server.Server, error) {
			return server.DialSSH(ctx, o)
		},
	}, nil
}

func claudeDir(home string) string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(home, ".claude")
}

// New — операции в окружении env.
func New(env Env) *Ops {
	o := &Ops{Env: env}
	o.Connect = o.connectSSH
	o.loginFlow = o.Login
	o.openServerPage = o.showInServerBrowser
	return o
}

// updateConfig меняет данные программы на компьютере по свежей копии:
// change правит её и говорит, сохранять ли.
func (o *Ops) updateConfig(change func(*config.Config) bool) {
	if cfg, err := o.Store.Load(); err == nil && change(&cfg) {
		_ = o.Store.Save(cfg)
	}
}

// Problem — остановка: что случилось и что делать, отдельно — подробности.
type Problem struct {
	What   string
	Do     string
	Detail string
}

func (p *Problem) Error() string {
	s := p.What
	if p.Do != "" {
		s += " — " + p.Do
	}
	return s
}

func problem(what, do string, detail error) *Problem {
	p := &Problem{What: what, Do: do}
	if detail != nil {
		p.Detail = detail.Error()
	}
	return p
}

// serverProblem — команда claudebox на сервере не выполнилась (обычно
// оборвалась связь).
func serverProblem(what string, err error) *Problem {
	return problem(what, "проверь связь с сервером ("+Cmd("check")+") и повтори", err)
}

// configProblem — не читаются или не пишутся свои настройки на компьютере.
func (o *Ops) configProblem(err error) *Problem {
	return problem("Не удалось прочитать или записать настройки claudebox на компьютере",
		"проверь, что папка "+o.Store.Dir+" доступна для записи, и повтори", err)
}

// ErrNotSetUp — claudebox на этом компьютере ещё не настроен.
var ErrNotSetUp = &Problem{
	What: "claudebox на этом компьютере ещё не настроен",
	Do:   "запусти " + Cmd("setup") + " и введи адрес и пароль сервера из письма провайдера",
}

// connectSSH входит на настроенный сервер как dev по ключу claudebox.
func (o *Ops) connectSSH(ctx context.Context) (server.Server, error) {
	cfg, err := o.Store.Load()
	if err != nil {
		return nil, o.configProblem(err)
	}
	if cfg.Addr == "" {
		return nil, ErrNotSetUp
	}
	key, _, err := sshkeys.EnsureKey(o.SSHDir, sshkeys.Comment(o.Hostname))
	if err != nil {
		return nil, problem("Не удалось прочитать ключ claudebox в папке "+o.SSHDir, "проверь, что папка доступна, и запусти "+Cmd("setup"), err)
	}
	srv, err := o.DialSSH(ctx, server.DialOptions{Addr: cfg.Addr, User: "dev", Signer: key.Signer, HostKey: savedHostKey(cfg.HostKey)})
	if err != nil {
		return nil, explainDial(cfg.Addr, err)
	}
	return srv, nil
}

// savedHostKey — запомненный отпечаток сервера; nil — его ещё нет (или
// запись испорчена), и первый вход запомнит отпечаток заново.
func savedHostKey(s string) ssh.PublicKey {
	if s == "" {
		return nil
	}
	pk, err := sshkeys.ParseKey(s)
	if err != nil {
		return nil
	}
	return pk
}

// explainDial переводит ошибку входа в слова для ученика.
func explainDial(addr string, err error) error {
	host := HostOf(addr)
	var un *server.UnreachableError
	var auth *server.AuthError
	var hk *server.HostKeyChangedError
	switch {
	case errors.As(err, &hk):
		return problem("Отпечаток сервера изменился — если ты не переустанавливал сервер, не продолжай и напиши в чат курса",
			"если переустанавливал — запусти "+Cmd("setup")+" в окне терминала и ответь «да» на вопрос о переустановке", err)
	case errors.As(err, &un):
		return problem("Сервер не отвечает по адресу "+host,
			"проверь адрес в письме провайдера и что сервер включён в панели провайдера", err)
	case errors.As(err, &auth):
		return problem("Сервер "+host+" не пускает этот компьютер по ключу claudebox",
			"запусти "+Cmd("setup")+": он покажет, как добавить ключ этого компьютера", err)
	}
	return err
}

// HostOf — адрес сервера для сообщений: без порта, если порт 22.
func HostOf(addr string) string {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if p == "22" {
		return h
	}
	return addr
}

// remoteHome — домашняя папка пользователя на сервере.
func remoteHome(ctx context.Context, srv server.Server) (string, error) {
	out, err := server.Output(ctx, srv, `printf '%s' "$HOME"`)
	if err != nil {
		return "", serverProblem("Не удалось узнать домашнюю папку на сервере", err)
	}
	h := strings.TrimSpace(out)
	if h == "" {
		return "", serverProblem("На сервере не определилась домашняя папка", errors.New("пустой $HOME"))
	}
	return h, nil
}

// SessionPath — вспомогательная команда долгой задачи на сервере.
func SessionPath(home string) string { return home + "/.claudebox/bin/claudebox-session" }

// Помощники claudebox на сервере — для команд, которые выполняет оболочка
// (тильду раскрывает она). Без кавычек: команда долгой задачи проходит ещё
// и через командную строку терминала Windows.
const (
	browserHelper = `~/.claudebox/bin/claudebox-browser`
	sessionHelper = `~/.claudebox/bin/claudebox-session`
)

// ensureHelpers кладёт вспомогательные команды в ~/.claudebox/bin и
// настройки tmux, если на сервере их нет или они другой версии.
func ensureHelpers(ctx context.Context, srv server.Server) error {
	sum := scripts.HelpersSum()
	out, _ := server.Output(ctx, srv, `cat "$HOME/.claudebox/helpers.sum" 2>/dev/null || true`)
	if strings.TrimSpace(out) != sum {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		files := []struct {
			name string
			mode int64
			body string
		}{
			{"bin/claudebox-session", 0o755, scripts.Session},
			{"bin/claudebox-browser", 0o755, scripts.Browser},
			{"helpers.sum", 0o644, sum + "\n"},
		}
		for _, f := range files {
			if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.body)), ModTime: time.Now(), Typeflag: tar.TypeReg}); err != nil {
				return err
			}
			if _, err := io.WriteString(tw, f.body); err != nil {
				return err
			}
		}
		if err := tw.Close(); err != nil {
			return err
		}
		if _, err := server.OutputIn(ctx, srv, `mkdir -p "$HOME/.claudebox/bin" && tar -x -f - -C "$HOME/.claudebox"`, &buf); err != nil {
			return helpersProblem(err)
		}
	}
	if err := ensureTmuxConf(ctx, srv); err != nil {
		return helpersProblem(err)
	}
	return nil
}

func helpersProblem(err error) *Problem {
	return problem("Не удалось положить на сервер вспомогательные команды claudebox", "запусти "+Cmd("setup")+" ещё раз", err)
}

const tmuxBlock = `# >>> claudebox >>>
set -g mouse on
set -g history-limit 50000
set -sg escape-time 10
set -g default-terminal "screen-256color"
set -g set-clipboard on
# <<< claudebox <<<
`

// ensureTmuxConf ставит блок claudebox в ~/.tmux.conf (мышь, длинная
// история); остальные строки не трогаются.
func ensureTmuxConf(ctx context.Context, srv server.Server) error {
	old, _ := server.Output(ctx, srv, `cat "$HOME/.tmux.conf" 2>/dev/null || true`)
	next := replaceBlock(old, "# >>> claudebox >>>", "# <<< claudebox <<<", tmuxBlock)
	if next == old {
		return nil
	}
	_, err := server.OutputIn(ctx, srv, `cat > "$HOME/.tmux.conf.claudebox-tmp" && mv "$HOME/.tmux.conf.claudebox-tmp" "$HOME/.tmux.conf"`, strings.NewReader(next))
	return err
}

// replaceBlock заменяет блок между отметками или дописывает его в конец.
func replaceBlock(text, begin, end, block string) string {
	if i := strings.Index(text, begin); i >= 0 {
		if j := strings.Index(text[i:], end); j >= 0 {
			k := i + j + len(end)
			if k < len(text) && text[k] == '\n' {
				k++
			}
			return text[:i] + block + text[k:]
		}
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + block
}

// hasEvent — есть ли в выводе скрипта строка «@@name» (с аргументом или без).
func hasEvent(out, name string) bool {
	found := false
	e := &events{on: func(n, _ string) { found = found || n == name }}
	e.Write([]byte(out))
	e.Flush()
	return found
}

// sendPlan передаёт на сервер поток tar плана p на вход команды cmd.
// readErr — ошибка чтения файлов на компьютере; обрыв связи её не даёт.
func sendPlan(ctx context.Context, srv server.Server, cmd string, p *pack.Plan, progress func(done int64), stdout, stderr io.Writer) (runErr, readErr error) {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := p.Write(pw, "p/", progress)
		pw.CloseWithError(err)
		done <- err
	}()
	runErr = srv.Run(ctx, cmd, pr, stdout, stderr)
	pr.Close()
	if werr := <-done; werr != nil && !errors.Is(werr, io.ErrClosedPipe) {
		readErr = werr
	}
	return runErr, readErr
}

// events разбирает вывод скрипта: строки «@@…» отдаются в on, остальные — в log.
type events struct {
	on   func(name, arg string)
	log  func(line string)
	buf  []byte
	tail []string
}

func (e *events) Write(p []byte) (int, error) {
	e.buf = append(e.buf, p...)
	for {
		i := bytes.IndexByte(e.buf, '\n')
		if i < 0 {
			break
		}
		e.line(strings.TrimRight(string(e.buf[:i]), "\r"))
		e.buf = e.buf[i+1:]
	}
	return len(p), nil
}

func (e *events) Flush() {
	if len(e.buf) > 0 {
		e.line(string(e.buf))
		e.buf = nil
	}
}

func (e *events) line(l string) {
	if strings.HasPrefix(l, "@@") {
		name, arg, _ := strings.Cut(strings.TrimPrefix(l, "@@"), " ")
		if e.on != nil {
			e.on(name, arg)
		}
		return
	}
	e.tail = append(e.tail, l)
	if len(e.tail) > 40 {
		e.tail = e.tail[len(e.tail)-40:]
	}
	if e.log != nil {
		e.log(l)
	}
}

func (e *events) Tail(n int) string {
	t := e.tail
	if len(t) > n {
		t = t[len(t)-n:]
	}
	return strings.Join(t, "\n")
}

// scanKV разбирает строки ключ=значение.
func scanKV(text string) map[string]string {
	m := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}

// FormatBytes — объём по-русски: 1,2 ГБ, 340 МБ.
func FormatBytes(n int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return strings.Replace(fmt.Sprintf("%.1f ГБ", float64(n)/gb), ".", ",", 1)
	case n >= mb:
		return fmt.Sprintf("%d МБ", (n+mb/2)/mb)
	case n >= kb:
		return fmt.Sprintf("%d КБ", (n+kb/2)/kb)
	}
	return fmt.Sprintf("%d Б", n)
}
