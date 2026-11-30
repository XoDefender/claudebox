package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"claudebox/internal/server"
)

// Время ожидания этапов входа.
var (
	loginURLWait  = 90 * time.Second
	loginUserWait = 15 * time.Minute
	loginDoneWait = 90 * time.Second
	loginPoll     = 2 * time.Second
)

// LoginResult — итог входа.
type LoginResult struct {
	Email string
}

func reachMessage(reason string) string {
	switch reason {
	case "cloudflare":
		return "Claude не пускает адрес этого сервера: Cloudflare требует проверку «вы не робот» — выбери другую локацию или провайдера"
	default:
		return "Claude не пускает адрес этого сервера (недоступен в этом регионе) — выбери другую локацию или провайдера"
	}
}

// Reach — пускает ли Claude адрес сервера.
type Reach struct {
	Checked bool   // ответ получен
	Blocked string // "", region, cloudflare
	Status  string
}

var httpStatus = regexp.MustCompile(`HTTP/[0-9.]+ ([0-9]{3})`)

// ParseReach разбирает заголовки ответа claude.ai/login, полученные с сервера.
func ParseReach(headers string) Reach {
	h := strings.ToLower(headers)
	r := Reach{}
	if m := httpStatus.FindAllStringSubmatch(headers, -1); len(m) > 0 {
		r.Checked = true
		r.Status = m[len(m)-1][1]
	}
	switch {
	case strings.Contains(h, "cf-mitigated: challenge") || strings.Contains(h, "cf-mitigated:challenge"):
		r.Blocked = "cloudflare"
	case strings.Contains(h, "unavailable-in-region") || strings.Contains(h, "app-unavailable") || (strings.Contains(h, "location:") && strings.Contains(h, "unavailable")):
		r.Blocked = "region"
	case r.Status == "403":
		r.Blocked = "cloudflare"
	}
	return r
}

// CheckReach — проверка с самого сервера, пускает ли его Claude.
func CheckReach(ctx context.Context, srv server.Server) Reach {
	out, _ := server.Output(ctx, srv, `curl -sS -o /dev/null -D - --max-time 15 -A 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36' https://claude.ai/login 2>/dev/null | grep -iE '^(HTTP/|location:|cf-mitigated:)' || true`)
	return ParseReach(out)
}

var (
	authorizeURL = regexp.MustCompile(`https://[^\s"'<>]+/oauth/authorize\?[^\s"'<>]+`)
	paneOptions  = regexp.MustCompile(`(?i)(select login method|claude account with subscription|claude\.ai account|choose.*(account|login))`)
)

// FindLoginURL — ссылка входа в выводе claude auth login (последняя:
// при повторе окна вход начинается заново). Ссылка бывает короткой
// (…/oauth/authorize?<токен>) и полной (с client_id, state…).
func FindLoginURL(pane string) string {
	ms := authorizeURL.FindAllString(pane, -1)
	if len(ms) == 0 {
		return ""
	}
	u := strings.TrimRight(ms[len(ms)-1], ".,);")
	if q := u[strings.Index(u, "?")+1:]; len(q) < 16 {
		return "" // обрывок
	}
	return u
}

// Callback — куда браузер пришёл после входа.
type Callback struct {
	URL   string
	Code  string
	State string
	Local bool // перенаправление на localhost: код отдаётся Claude Code запросом на сервере
}

// codePageHosts — где Anthropic показывает код входа Claude Code.
var codePageHosts = map[string]bool{
	"platform.claude.com":   true,
	"console.anthropic.com": true,
	"claude.ai":             true,
	"claude.com":            true,
}

// FindCallback ищет среди вкладок браузера страницу с кодом входа.
func FindCallback(tabsJSON []byte) (Callback, bool) {
	var tabs []struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	}
	if json.Unmarshal(tabsJSON, &tabs) != nil {
		return Callback{}, false
	}
	for _, t := range tabs {
		u, err := url.Parse(t.URL)
		if err != nil {
			continue
		}
		q := u.Query()
		code := q.Get("code")
		if code == "" {
			continue
		}
		host := strings.ToLower(u.Hostname())
		local := host == "localhost" || host == "127.0.0.1" || host == "::1"
		switch {
		case local && strings.Contains(u.Path, "callback"):
		case codePageHosts[host] && u.Scheme == "https" && strings.HasSuffix(u.Path, "/oauth/code/callback"):
		default:
			// Промежуточные страницы входа (через Google и т. п.) тоже несут
			// code=, но этот код — не для Claude Code.
			continue
		}
		return Callback{URL: t.URL, Code: code, State: q.Get("state"), Local: local}, true
	}
	return Callback{}, false
}

// AuthState — вошёл ли Claude Code на сервере.
type AuthState struct {
	Installed bool
	Version   string
	LoggedIn  bool
	Email     string
}

var emailRe = regexp.MustCompile(`"email(?:Address)?"\s*:\s*"([^"]+)"`)

// ParseAuth разбирает факты о входе.
func ParseAuth(f map[string]string) AuthState {
	st := AuthState{Version: f["claude_version"]}
	st.Installed = st.Version != ""
	status := f["auth_status"]
	ls := strings.ToLower(status)
	switch {
	case strings.Contains(ls, `"loggedin": true`) || strings.Contains(ls, `"loggedin":true`):
		st.LoggedIn = true
	case strings.Contains(ls, `"loggedin": false`) || strings.Contains(ls, `"loggedin":false`) || strings.Contains(ls, "not logged in"):
		st.LoggedIn = false
	case strings.Contains(ls, "logged in"):
		st.LoggedIn = true
	default:
		st.LoggedIn = f["credentials"] == "1"
	}
	if m := emailRe.FindStringSubmatch(status); m != nil {
		st.Email = m[1]
	} else if st.LoggedIn {
		st.Email = f["account_email"]
	}
	return st
}

func (o *Ops) authState(ctx context.Context, srv server.Server) AuthState {
	out, _ := server.Output(ctx, srv, `export PATH="$HOME/.local/bin:$PATH"
printf 'claude_version=%s\n' "$(claude --version 2>/dev/null | head -1)"
printf 'auth_status=%s\n' "$(claude auth status 2>/dev/null | tr '\r\n' '  ')"
if [ -s "$HOME/.claude/.credentials.json" ]; then echo credentials=1; else echo credentials=0; fi
printf 'account_email=%s\n' "$(grep -o '"emailAddress"[[:space:]]*:[[:space:]]*"[^"]*"' "$HOME/.claude.json" 2>/dev/null | head -1 | sed 's/.*"\([^"]*\)"$/\1/')"`)
	return ParseAuth(scanKV(out))
}

const loginTmux = `tmux -L claudebox-login`

// Login — вход в Claude через браузер на сервере: Claude видит один адрес и
// одну страну — сервера. Вход Claude Code запускается на сервере, его ссылка
// открывается в браузере сервера, вкладка — на компьютере. Код со страницы
// после входа берётся из адреса вкладки через отладочный интерфейс браузера и
// передаётся Claude Code — копировать между окнами ничего не надо.
func (o *Ops) Login(ctx context.Context, srv server.Server, ui UI) (*LoginResult, error) {
	ui.Note("Проверяю, пускает ли Claude адрес сервера…")
	reach := CheckReach(ctx, srv)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if reach.Blocked != "" {
		return nil, &Problem{What: reachMessage(reach.Blocked), Do: "смени локацию сервера в панели провайдера или возьми сервер у другого провайдера; страны, где Claude доступен, — на anthropic.com/supported-countries"}
	}
	if !reach.Checked {
		ui.Warn("Сервер не смог открыть claude.ai — проверить доступ заранее не вышло, пробую войти")
	}
	if st := o.authState(ctx, srv); ctx.Err() != nil {
		return nil, ctx.Err()
	} else if !st.Installed {
		return nil, &Problem{What: "Claude Code на сервере не установлен", Do: "запусти claudebox setup"}
	}

	b, err := o.StartBrowser(ctx, srv, ui)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	defer server.Output(context.Background(), srv, loginTmux+` kill-server 2>/dev/null || true`)

	// Вход Claude Code — в отдельном tmux: ему нужен терминал. Окно широкое,
	// чтобы длинная ссылка не переносилась.
	start := loginTmux + ` kill-server 2>/dev/null || true
` + loginTmux + ` new-session -d -s login -x 1000 -y 50 'export PATH="$HOME/.local/bin:$PATH"; claude auth login; sleep 120'`
	if _, err := server.Output(ctx, srv, start); err != nil {
		return nil, problem("Не удалось запустить вход Claude Code на сервере", "повтори: claudebox login", err)
	}
	loginURL, err := waitLoginURL(ctx, srv)
	if err != nil {
		return nil, err
	}
	if _, err := server.Output(ctx, srv, browserHelper+` open `+server.Quote(url.QueryEscape(loginURL))); err != nil {
		return nil, problem("Не удалось открыть страницу входа в браузере сервера", "повтори: claudebox login", err)
	}
	if err := o.Desktop.OpenURL(b.URL); err != nil {
		ui.Warn("Открой в браузере компьютера: " + b.URL)
	}
	ui.Note("Во вкладке " + b.URL + " открыт браузер сервера со страницей входа Claude. Войди в свой аккаунт — дальше всё произойдёт само. Ctrl+C — прервать вход.")

	cb, err := waitCallback(ctx, srv)
	if err != nil {
		return nil, err
	}
	if cb.Local {
		_, err = server.Output(ctx, srv, `curl -sS --max-time 20 `+server.Quote(cb.URL)+` >/dev/null`)
	} else {
		code := cb.Code
		if cb.State != "" {
			code += "#" + cb.State
		}
		_, err = server.Output(ctx, srv, loginTmux+` send-keys -t login -l -- `+server.Quote(code)+` && sleep 0.5 && `+loginTmux+` send-keys -t login Enter`)
	}
	if err != nil {
		return nil, problem("Не удалось передать код входа Claude Code", "повтори: claudebox login", err)
	}
	ui.Note("Код входа передан Claude Code на сервере, проверяю вход…")
	deadline := time.Now().Add(loginDoneWait)
	for time.Now().Before(deadline) {
		if st := o.authState(ctx, srv); st.LoggedIn {
			return &LoginResult{Email: st.Email}, nil
		}
		if err := sleepCtx(ctx, loginPoll); err != nil {
			return nil, err
		}
	}
	pane, _ := server.Output(ctx, srv, loginTmux+` capture-pane -p -J -t login 2>/dev/null || true`)
	return nil, &Problem{What: "Claude Code не подтвердил вход", Do: "повтори: claudebox login", Detail: strings.TrimSpace(pane)}
}

func waitLoginURL(ctx context.Context, srv server.Server) (string, error) {
	deadline := time.Now().Add(loginURLWait)
	pressed := false
	var pane string
	for time.Now().Before(deadline) {
		pane, _ = server.Output(ctx, srv, loginTmux+` capture-pane -p -J -t login -S -200 2>/dev/null || true`)
		if u := FindLoginURL(pane); u != "" {
			return u, nil
		}
		// Если Claude Code спрашивает способ входа — первый пункт: аккаунт Claude.
		if !pressed && paneOptions.MatchString(pane) {
			pressed = true
			_, _ = server.Output(ctx, srv, loginTmux+` send-keys -t login Enter`)
		}
		if err := sleepCtx(ctx, loginPoll); err != nil {
			return "", err
		}
	}
	return "", &Problem{What: "Claude Code на сервере не выдал ссылку входа", Do: "повтори: claudebox login", Detail: strings.TrimSpace(pane)}
}

func waitCallback(ctx context.Context, srv server.Server) (Callback, error) {
	deadline := time.Now().Add(loginUserWait)
	for time.Now().Before(deadline) {
		out, _ := server.Output(ctx, srv, browserHelper+` tabs 2>/dev/null || true`)
		if cb, ok := FindCallback([]byte(out)); ok {
			return cb, nil
		}
		if err := sleepCtx(ctx, loginPoll); err != nil {
			return Callback{}, err
		}
	}
	return Callback{}, &Problem{
		What: fmt.Sprintf("Вход в Claude не завершён за %d минут", int(loginUserWait.Minutes())),
		Do:   "войти можно позже: claudebox → «Войти в Claude» (или claudebox login)",
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
