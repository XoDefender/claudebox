package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"claudebox/internal/config"
	"claudebox/internal/scripts"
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
		return "Claude не пускает адрес этого сервера: Cloudflare закрыл к нему доступ — выбери другую локацию или провайдера"
	default:
		return "Claude не пускает адрес этого сервера (недоступен в этом регионе) — выбери другую локацию или провайдера"
	}
}

// Reach — пускает ли Claude адрес сервера.
type Reach struct {
	Checked bool   // ответ получен
	Blocked string // "", region, cloudflare
	Status  string // код ответа API Anthropic
	Country string // страна сервера глазами Cloudflare (DE)
}

// unsupportedCountries — страны, где Claude точно недоступен.
var unsupportedCountries = map[string]bool{
	"RU": true, "BY": true, "CN": true, "HK": true, "MO": true,
	"IR": true, "KP": true, "SY": true, "CU": true,
}

// ParseReach разбирает ответ API Anthropic с сервера («код тип_ошибки»,
// facts.sh) и страну сервера: из закрытой страны API отвечает 403 forbidden,
// из открытой — 401 (нет ключа); 403 без ответа API — страница Cloudflare.
func ParseReach(apiAnswer, country string) Reach {
	r := Reach{Country: strings.ToUpper(strings.TrimSpace(country))}
	f := strings.Fields(apiAnswer)
	if len(f) > 0 && len(f[0]) == 3 && f[0] != "000" {
		r.Checked, r.Status = true, f[0]
		typ := ""
		if len(f) > 1 {
			typ = f[1]
		}
		switch {
		case r.Status == "403" && typ == "forbidden":
			r.Blocked = "region"
		case r.Status == "403" && typ == "":
			r.Blocked = "cloudflare"
		}
	}
	if r.Blocked == "" && unsupportedCountries[r.Country] {
		r.Checked, r.Blocked = true, "region"
	}
	return r
}

// reachOf — доступ к Claude по фактам с сервера.
func reachOf(f map[string]string) Reach { return ParseReach(f["reach"], traceLoc(f["trace"])) }

// CheckReach — проверка с самого сервера, пускает ли его Claude.
func CheckReach(ctx context.Context, srv server.Server) Reach {
	out, _ := server.Output(ctx, srv, "bash -c "+server.Quote(scripts.Facts)+" claudebox-facts reach")
	return reachOf(scanKV(out))
}

// challengeTitles — заголовки страницы проверки Cloudflare «вы не робот».
var challengeTitles = []string{"just a moment", "attention required", "один момент", "verify you are human", "подтвердите, что вы человек"}

// ChallengeTab — во вкладке claude.ai открыта проверка Cloudflare.
func ChallengeTab(tabsJSON []byte) bool {
	var tabs []struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if json.Unmarshal(tabsJSON, &tabs) != nil {
		return false
	}
	for _, t := range tabs {
		u, err := url.Parse(t.URL)
		if err != nil {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if host != "claude.ai" && !strings.HasSuffix(host, ".claude.ai") && host != "claude.com" && !strings.HasSuffix(host, ".claude.com") {
			continue
		}
		title := strings.ToLower(t.Title)
		for _, c := range challengeTitles {
			if strings.Contains(title, c) {
				return true
			}
		}
	}
	return false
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

// claudeLoginPage — страница входа claude.ai; с неё же регистрируются.
const claudeLoginPage = "https://claude.ai/login"

// accountWait — сколько ждать входа или регистрации на claude.ai: регистрация
// с подтверждением почты идёт дольше входа.
var accountWait = 30 * time.Minute

// chatPaths — страницы claude.ai, куда попадает только вошедший: вкладка на
// одной из них значит, что аккаунт есть и вход выполнен. Страницы входа,
// регистрации и знакомства сюда не входят.
var chatPaths = []string{"/new", "/chat/", "/recents", "/projects", "/project/", "/settings", "/upgrade"}

// SignedInTab — среди вкладок браузера claude.ai открыт на странице чата.
func SignedInTab(tabsJSON []byte) bool {
	var tabs []struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(tabsJSON, &tabs) != nil {
		return false
	}
	for _, t := range tabs {
		u, err := url.Parse(t.URL)
		if err != nil || u.Scheme != "https" || strings.ToLower(u.Hostname()) != "claude.ai" {
			continue
		}
		for _, p := range chatPaths {
			if u.Path == strings.TrimSuffix(p, "/") || strings.HasPrefix(u.Path, p) {
				return true
			}
		}
	}
	return false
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
	// Plan — подписка аккаунта из статуса Claude Code (subscriptionType):
	// pro, max, team, enterprise, free; "" — статус её не назвал.
	Plan string
}

// Free — Claude Code вошёл в аккаунт без подписки.
func (s AuthState) Free() bool {
	switch s.Plan {
	case "", "pro", "max", "team", "enterprise":
		return false
	}
	return s.LoggedIn
}

var (
	emailRe = regexp.MustCompile(`"email(?:Address)?"\s*:\s*"([^"]+)"`)
	planRe  = regexp.MustCompile(`"subscriptionType"\s*:\s*"([^"]*)"`)
	// noSubscriptionRe — Claude Code говорит, что без подписки Pro или Max он
	// не работает («Claude Max or Pro is required to connect to Claude Code»).
	noSubscriptionRe = regexp.MustCompile(`(?i)(max or pro is required|pro or max is required|requires? an? (claude )?(pro|max)|(pro|max) (plan |subscription )?(is )?required|subscription (is )?required|no active subscription|subscription (has )?(expired|ended)|upgrade (to|your) (claude )?(pro|max|plan))`)
)

// NoSubscriptionText — в тексте Claude Code сказано, что нужна подписка.
func NoSubscriptionText(s string) bool { return noSubscriptionRe.MatchString(s) }

// NoSubscriptionError — у аккаунта Claude нет подписки Pro или Max: это
// этап «Подписка» claudebox start, а не сбой. Печатается как Problem.
type NoSubscriptionError struct{ *Problem }

func (e *NoSubscriptionError) Unwrap() error { return e.Problem }

// regionAdvice — что делать, когда Claude не пускает адрес сервера.
const regionAdvice = "смени локацию сервера в панели провайдера или возьми сервер у другого провайдера; страны, где Claude доступен, — на anthropic.com/supported-countries"

// RegionBlockedError — Claude не пускает адрес сервера (страна или сеть
// провайдера): входом и подпиской это не лечится, нужен другой сервер.
type RegionBlockedError struct{ *Problem }

func (e *RegionBlockedError) Unwrap() error { return e.Problem }

// IsRegionBlocked — остановка из-за того, что Claude не пускает адрес сервера.
func IsRegionBlocked(err error) bool {
	var e *RegionBlockedError
	return errors.As(err, &e)
}

// StoppedError — ученик не довёл этап: закрыл вкладку или долго не
// возвращался. Не сбой: claudebox start продолжит с этого этапа.
type StoppedError struct{ *Problem }

func (e *StoppedError) Unwrap() error { return e.Problem }

// IsStopped — этап остановлен, потому что ученик ушёл.
func IsStopped(err error) bool {
	var e *StoppedError
	return errors.As(err, &e)
}

// IsNoSubscription — остановка из-за того, что у аккаунта нет подписки.
func IsNoSubscription(err error) bool {
	var e *NoSubscriptionError
	return errors.As(err, &e)
}

// noSubscription — остановка «нет подписки».
func noSubscription(detail string) error {
	return &NoSubscriptionError{&Problem{
		What:   "У аккаунта Claude нет подписки Pro или Max — без неё Claude Code не работает",
		Do:     "оформи подписку и продолжи: " + Cmd("start"),
		Detail: strings.TrimSpace(detail),
	}}
}

// loginPane — что сейчас в окне входа Claude Code; history — с прокруткой
// назад (длинная ссылка входа могла уехать вверх).
func loginPane(ctx context.Context, srv server.Server, history bool) string {
	cmd := loginTmux + ` capture-pane -p -J -t login`
	if history {
		cmd += ` -S -200`
	}
	out, _ := server.Output(ctx, srv, cmd+` 2>/dev/null || true`)
	return out
}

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
	if m := planRe.FindStringSubmatch(status); m != nil {
		st.Plan = strings.ToLower(m[1])
	} else if st.LoggedIn {
		st.Plan = strings.ToLower(strings.TrimSpace(f["plan"]))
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
		return nil, &RegionBlockedError{&Problem{What: reachMessage(reach.Blocked), Do: regionAdvice}}
	}
	if !reach.Checked {
		ui.Warn("Сервер не смог связаться с Anthropic — проверить доступ заранее не вышло, пробую войти")
	}
	if st := o.authState(ctx, srv); ctx.Err() != nil {
		return nil, ctx.Err()
	} else if !st.Installed {
		return nil, &Problem{What: "Claude Code на сервере не установлен", Do: "запусти " + Cmd("setup")}
	}

	b, err := o.StartBrowser(ctx, srv, ui)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	defer server.Output(context.Background(), srv, loginTmux+` kill-server 2>/dev/null || true`)

	// Аккаунт: вход или регистрация на claude.ai в браузере сервера. Кто уже
	// входил, проходит сам — страница входа сразу уходит на чат.
	if err := o.signIn(ctx, srv, b, ui); err != nil {
		return nil, err
	}

	// Вход Claude Code — в отдельном tmux: ему нужен терминал. Окно широкое,
	// чтобы длинная ссылка не переносилась.
	start := loginTmux + ` kill-server 2>/dev/null || true
` + loginTmux + ` new-session -d -s login -x 1000 -y 50 'export PATH="$HOME/.local/bin:$PATH"; claude auth login; sleep 120'`
	if _, err := server.Output(ctx, srv, start); err != nil {
		return nil, problem("Не удалось запустить вход Claude Code на сервере", "повтори: "+Cmd("login"), err)
	}
	loginURL, err := waitLoginURL(ctx, srv)
	if err != nil {
		return nil, err
	}
	if err := openInServerBrowser(ctx, srv, loginURL); err != nil {
		return nil, err
	}
	ui.Note("Во вкладке открылась страница подтверждения входа Claude Code — подтверди его (кнопка «Authorize»). Дальше всё произойдёт само. Если там написано, что нужна подписка Pro или Max, — нажми Ctrl+C: продолжишь после оплаты.")

	cb, err := waitCallback(ctx, srv, b, ui)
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
		return nil, problem("Не удалось передать код входа Claude Code", "повтори: "+Cmd("login"), err)
	}
	ui.Note("Код входа передан Claude Code на сервере, проверяю вход…")
	deadline := time.Now().Add(loginDoneWait)
	for time.Now().Before(deadline) {
		if st := o.authState(ctx, srv); st.LoggedIn {
			return &LoginResult{Email: st.Email}, nil
		}
		if pane := loginPane(ctx, srv, false); NoSubscriptionText(pane) {
			return nil, noSubscription(pane)
		}
		if err := sleepCtx(ctx, loginPoll); err != nil {
			return nil, err
		}
	}
	pane := loginPane(ctx, srv, false)
	return nil, &Problem{What: "Claude Code не подтвердил вход", Do: "повтори: " + Cmd("login"), Detail: strings.TrimSpace(pane)}
}

func waitLoginURL(ctx context.Context, srv server.Server) (string, error) {
	deadline := time.Now().Add(loginURLWait)
	pressed := false
	var pane string
	for time.Now().Before(deadline) {
		pane = loginPane(ctx, srv, true)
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
	return "", &Problem{What: "Claude Code на сервере не выдал ссылку входа", Do: "повтори: " + Cmd("login"), Detail: strings.TrimSpace(pane)}
}

// challengeWarnAfter — сколько вкладка claude.ai может стоять на проверке
// Cloudflare, прежде чем ученик получит совет.
var challengeWarnAfter = 30 * time.Second

func waitCallback(ctx context.Context, srv server.Server, b *BrowserSession, ui UI) (Callback, error) {
	var cb Callback
	refused := ""
	polls := 0
	err := waitTabs(ctx, srv, b, ui, "Вход Claude Code", loginUserWait, func(tabs []byte) (found bool) {
		if cb, found = FindCallback(tabs); found {
			return true
		}
		// Изредка — окно входа Claude Code: без подписки он может отказать
		// сам, не дождавшись кода.
		if polls++; polls%5 == 0 {
			if pane := loginPane(ctx, srv, false); NoSubscriptionText(pane) {
				refused = pane
				return true
			}
		}
		return false
	})
	if err != nil {
		return Callback{}, err
	}
	if refused != "" {
		return Callback{}, noSubscription(refused)
	}
	return cb, nil
}

// signIn — аккаунт claude.ai: в браузере сервера открывается страница входа
// (с неё же регистрируются), на компьютере — вкладка с этим браузером.
// Программа ждёт, пока вкладка дойдёт до страницы чата, и запоминает, что
// аккаунт есть.
func (o *Ops) signIn(ctx context.Context, srv server.Server, b *BrowserSession, ui UI) error {
	if err := openInServerBrowser(ctx, srv, claudeLoginPage); err != nil {
		return err
	}
	o.openTab(b, ui)
	ui.Note("Во вкладке " + b.URL + " открыт браузер сервера со страницей claude.ai. Войди в свой аккаунт Claude или зарегистрируйся (" + courseGuideNote("как зарегистрироваться") + ") — программа заметит это сама. Ctrl+C — прервать.")
	if err := waitTabs(ctx, srv, b, ui, "Вход на claude.ai", accountWait, SignedInTab); err != nil {
		return err
	}
	o.rememberAccount()
	ui.Info("Аккаунт Claude: вход на claude.ai выполнен")
	return nil
}

// rememberAccount отмечает в данных программы, что аккаунт Claude есть.
func (o *Ops) rememberAccount() {
	o.updateConfig(func(c *config.Config) bool {
		changed := !c.ClaudeAccount
		c.ClaudeAccount = true
		return changed
	})
}

// openInServerBrowser открывает страницу в браузере сервера.
func openInServerBrowser(ctx context.Context, srv server.Server, page string) error {
	if _, err := server.Output(ctx, srv, browserHelper+` open `+server.Quote(url.QueryEscape(page))); err != nil {
		return problem("Не удалось открыть страницу в браузере сервера", "повтори: "+Cmd("start"), err)
	}
	return nil
}

// openTab открывает на компьютере вкладку с браузером сервера.
func (o *Ops) openTab(b *BrowserSession, ui UI) {
	if err := o.Desktop.OpenURL(b.URL); err != nil {
		ui.Warn("Открой в браузере компьютера: " + b.URL)
	}
}

// waitTabs опрашивает вкладки браузера сервера, пока found их не узнает.
// Ученик закрыл вкладку или не вернулся за wait — StoppedError: этап stage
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
			return &StoppedError{&Problem{What: stage + " не завершён: вкладка с браузером сервера закрыта", Do: "продолжить: " + Cmd("start")}}
		case !time.Now().Before(deadline):
			return &StoppedError{&Problem{What: fmt.Sprintf("%s не завершён за %d мин.", stage, int(wait.Minutes())), Do: "продолжить: " + Cmd("start")}}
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
