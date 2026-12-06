package ops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"claudebox/internal/config"
	"claudebox/internal/server"
)

// startUI — recUI плюс ответ «подписка оформлена?»; paid вызывается, когда
// ученик отвечает «да», — так тест «оплачивает» подписку.
type startTestUI struct {
	*recUI
	paidAnswer bool
	paid       func()
}

func (u startTestUI) ConfirmPaid(q string) bool {
	u.add("paid? " + q)
	if u.paidAnswer && u.paid != nil {
		u.paid()
	}
	return u.paidAnswer
}

// startEnv — сервер с подменённым Claude Code: вход хранит план аккаунта в
// файле, проверочный вопрос без платного плана отвечает отказом.
type startEnv struct {
	*testEnv
	plan   string // план аккаунта Claude: max, pro, free
	logins int
	pages  []string
}

func newStartEnv(t *testing.T, plan string) *startEnv {
	e := &startEnv{testEnv: newTestEnv(t), plan: plan}
	fakeBin(t, e.srv, "claude", `S="$HOME/.fake-claude-plan"
case "$1" in
--version) echo "2.0.0 (Claude Code)" ;;
auth)
	case "$2" in
	status) if [ -f "$S" ]; then printf '{"loggedIn": true, "email": "me@example.com", "subscriptionType": "%s"}\n' "$(cat "$S")"; else echo '{"loggedIn": false}'; fi ;;
	logout) rm -f "$S" ;;
	esac ;;
-p) case "$(cat "$S" 2>/dev/null)" in max|pro) echo "Готово" ;; *) echo "Claude Max or Pro is required to connect to Claude Code"; exit 1 ;; esac ;;
esac`)
	e.ops.loginFlow = func(ctx context.Context, srv server.Server, ui UI) (*LoginResult, error) {
		e.logins++
		e.ops.rememberAccount()
		e.setLoggedIn(t, e.plan)
		return &LoginResult{Email: "me@example.com"}, nil
	}
	e.ops.openServerPage = func(ctx context.Context, srv server.Server, ui UI, page string) (func(), error) {
		e.pages = append(e.pages, page)
		return func() {}, nil
	}
	return e
}

// setLoggedIn — Claude Code на сервере вошёл с планом plan.
func (e *startEnv) setLoggedIn(t *testing.T, plan string) {
	if err := os.WriteFile(filepath.Join(e.srv.Home, ".fake-claude-plan"), []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
}

// К45, К13: уже вошёл с подпиской — без входа и без страниц, Claude отвечает.
func TestStartAlreadyReady(t *testing.T) {
	e := newStartEnv(t, "max")
	e.setLoggedIn(t, "max")
	res, err := e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{}})
	if err != nil || !res.Ready || e.logins != 0 || len(e.pages) != 0 {
		t.Fatalf("res=%+v err=%v входов=%d страниц=%v", res, err, e.logins, e.pages)
	}
}

// К45: не вошёл, подписка у аккаунта есть — вход и проверка.
func TestStartLoginWithSubscription(t *testing.T) {
	e := newStartEnv(t, "pro")
	res, err := e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{}})
	if err != nil || !res.Ready || res.Account != "me@example.com" || e.logins != 1 {
		t.Fatalf("res=%+v err=%v входов=%d", res, err, e.logins)
	}
	if cfg, _ := e.ops.Store.Load(); !cfg.ClaudeAccount {
		t.Fatal("аккаунт не запомнен")
	}
}

// К45, К49: без подписки — страница подписки в браузере сервера; «не сейчас» —
// не ошибка, а «осталась подписка».
func TestStartNoSubscriptionLater(t *testing.T) {
	e := newStartEnv(t, "free")
	res, err := e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{}})
	if err != nil || res.Ready || res.Missing != MissingSubscription {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(e.pages) != 1 || e.pages[0] != claudeUpgradePage {
		t.Fatalf("страницы: %v", e.pages)
	}
}

// К45: оплатил во время ожидания — вход заново, и Claude отвечает.
func TestStartPaysAndContinues(t *testing.T) {
	e := newStartEnv(t, "free")
	ui := startTestUI{recUI: &recUI{}, paidAnswer: true, paid: func() { e.plan = "max" }}
	res, err := e.ops.Start(context.Background(), e.srv, ui)
	if err != nil || !res.Ready {
		t.Fatalf("res=%+v err=%v\n%s", res, err, ui.text())
	}
	if e.logins != 2 || len(e.pages) != 1 {
		t.Fatalf("входов=%d страниц=%v", e.logins, e.pages)
	}
}

// Вход Claude Code сам отказал без подписки — тот же этап «Подписка».
func TestStartLoginRefusedWithoutSubscription(t *testing.T) {
	e := newStartEnv(t, "free")
	e.ops.loginFlow = func(ctx context.Context, srv server.Server, ui UI) (*LoginResult, error) {
		e.logins++
		e.ops.rememberAccount()
		return nil, noSubscription("Claude Max or Pro is required to connect to Claude Code")
	}
	res, err := e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{}})
	if err != nil || res.Missing != MissingSubscription || len(e.pages) != 1 {
		t.Fatalf("res=%+v err=%v страниц=%v", res, err, e.pages)
	}
}

// К49: прерванный этап — не ошибка; следующий запуск знает, с чего начать.
func TestStartInterrupted(t *testing.T) {
	blocking := func(e *startEnv, account bool) {
		e.ops.loginFlow = func(ctx context.Context, srv server.Server, ui UI) (*LoginResult, error) {
			if account {
				e.ops.rememberAccount()
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	// Аккаунт ещё не создан.
	e := newStartEnv(t, "max")
	blocking(e, false)
	res, err := e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{interruptAfter: 20 * time.Millisecond}})
	if err != nil || res.Missing != MissingAccount {
		t.Fatalf("без аккаунта: res=%+v err=%v", res, err)
	}
	// Аккаунт есть, вход Claude Code прерван.
	e = newStartEnv(t, "max")
	blocking(e, true)
	res, err = e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{interruptAfter: 20 * time.Millisecond}})
	if err != nil || res.Missing != MissingLogin {
		t.Fatalf("вход прерван: res=%+v err=%v", res, err)
	}
	// Прервал, потому что вкладка сказала «нужна подписка».
	e = newStartEnv(t, "max")
	blocking(e, true)
	res, err = e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{interruptAfter: 20 * time.Millisecond, confirm: true}})
	if err != nil || res.Missing != MissingSubscription || len(e.pages) != 1 {
		t.Fatalf("вкладка просит подписку: res=%+v err=%v страниц=%v", res, err, e.pages)
	}
}

// Уже известно, что подписки нет, — claudebox start сразу открывает страницу
// оплаты (вход Claude Code без подписки всё равно откажет), а после оплаты
// входит и проверяет Claude.
func TestStartKnownNoSubscriptionPageFirst(t *testing.T) {
	for _, pays := range []bool{false, true} {
		e := newStartEnv(t, "free")
		cfg, _ := e.ops.Store.Load()
		cfg.ClaudeAccount, cfg.ClaudeMissing = true, string(MissingSubscription)
		e.ops.Store.Save(cfg)
		ui := startTestUI{recUI: &recUI{}, paidAnswer: pays, paid: func() { e.plan = "max" }}
		res, err := e.ops.Start(context.Background(), e.srv, ui)
		if err != nil || len(e.pages) != 1 || e.pages[0] != claudeUpgradePage {
			t.Fatalf("оплатил=%v: res=%+v err=%v страниц=%v", pays, res, err, e.pages)
		}
		switch {
		case !pays && (e.logins != 0 || res.Missing != MissingSubscription):
			t.Fatalf("не оплатил: входов=%d res=%+v", e.logins, res)
		case pays && (e.logins != 1 || !res.Ready):
			t.Fatalf("оплатил: входов=%d res=%+v\n%s", e.logins, res, ui.text())
		}
	}
}

// К44, К15: в установке без подписки этап заканчивается сразу — без страницы
// оплаты и без ожидания, с «осталась подписка».
func TestSetupStageWithoutSubscription(t *testing.T) {
	e := newStartEnv(t, "free")
	res, err := e.ops.Start(context.Background(), e.srv, &recUI{})
	if err != nil || res.Ready || res.Missing != MissingSubscription {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(e.pages) != 0 {
		t.Fatalf("в установке открылась страница оплаты: %v", e.pages)
	}
	// Подписка уже была — установка доходит до работающего Claude сама.
	e = newStartEnv(t, "max")
	res, err = e.ops.Start(context.Background(), e.srv, &recUI{})
	if err != nil || !res.Ready {
		t.Fatalf("с подпиской: res=%+v err=%v", res, err)
	}
}

// К47: новый проект — пустая папка с git в ~/projects; занятое имя не
// трогается, негодные имена отвергаются до сервера.
func TestNewProject(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	path, taken, err := e.ops.NewProject(ctx, e.srv, " my-site ")
	if err != nil || taken || path != e.srv.Home+"/projects/my-site" {
		t.Fatalf("path=%q taken=%v err=%v", path, taken, err)
	}
	if !exists(filepath.Join(path, ".git")) {
		t.Fatal("в новом проекте нет git")
	}
	write(t, filepath.Join(path, "index.html"), "моё")
	if _, taken, err := e.ops.NewProject(ctx, e.srv, "my-site"); err != nil || !taken {
		t.Fatalf("занятое имя: taken=%v err=%v", taken, err)
	}
	if read(t, filepath.Join(path, "index.html")) != "моё" {
		t.Fatal("существующий проект тронут")
	}
	for _, bad := range []string{"", ".hidden", "a/b", `a\b`, "x\ny"} {
		if _, _, err := e.ops.NewProject(ctx, e.srv, bad); err == nil {
			t.Errorf("имя %q принято", bad)
		}
	}
	if _, _, err := e.ops.NewProject(ctx, e.srv, "сайт визитка"); err != nil {
		t.Fatalf("имя с пробелом и кириллицей: %v", err)
	}
}

// К48: строка над меню знает, чего не хватает, — по статусу Claude Code и
// данным программы.
func TestMissingForHeader(t *testing.T) {
	in := AuthState{Installed: true, LoggedIn: true, Plan: "max"}
	free := AuthState{Installed: true, LoggedIn: true, Plan: "free"}
	out := AuthState{Installed: true}
	cases := []struct {
		st   AuthState
		cfg  config.Config
		want Missing
	}{
		{in, config.Config{}, ""},
		{free, config.Config{ClaudeAccount: true}, MissingSubscription},
		{out, config.Config{}, MissingAccount},
		{out, config.Config{ClaudeAccount: true}, MissingLogin},
		{out, config.Config{ClaudeAccount: true, ClaudeMissing: "subscription"}, MissingSubscription},
		// Статус не назвал план, а проверочный вопрос получил отказ.
		{AuthState{Installed: true, LoggedIn: true}, config.Config{ClaudeAccount: true, ClaudeMissing: "subscription"}, MissingSubscription},
		{in, config.Config{ClaudeAccount: true, ClaudeMissing: "check"}, MissingCheck},
		{out, config.Config{ClaudeMissing: "region"}, MissingRegion},
		// Вошёл заново после «не ответил» — прежний итог устарел.
		{out, config.Config{ClaudeAccount: true, ClaudeMissing: "check"}, MissingLogin},
	}
	for _, c := range cases {
		if got := missingForHeader(c.st, c.cfg); got != c.want {
			t.Errorf("%+v %+v: %q, ждали %q", c.st, c.cfg, got, c.want)
		}
	}
	// План из файла входа (быстрые факты) — когда статус его не назвал.
	if st := ParseAuth(map[string]string{"claude_version": "2", "credentials": "1", "plan": "free"}); !st.FreePlan() {
		t.Fatalf("план из фактов не учтён: %+v", st)
	}
}

// «Подписки нет» запоминается для строки над меню и забывается, когда Claude
// заработал.
func TestStartRemembersNoSubscription(t *testing.T) {
	e := newStartEnv(t, "free")
	if _, err := e.ops.Start(context.Background(), e.srv, &recUI{}); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := e.ops.Store.Load(); cfg.ClaudeMissing != string(MissingSubscription) {
		t.Fatalf("«нет подписки» не запомнено: %q", cfg.ClaudeMissing)
	}
	e.plan = "max"
	e.setLoggedIn(t, "max")
	if res, err := e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{}}); err != nil || !res.Ready {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if cfg, _ := e.ops.Store.Load(); cfg.ClaudeMissing != "" {
		t.Fatalf("«нет подписки» не забыто: %q", cfg.ClaudeMissing)
	}
}

// К49: ученик ушёл (закрыл вкладку, долго не возвращался) — как Ctrl+C: не
// ошибка, а итог «чего не хватает»; следующий запуск продолжит с того же этапа.
func TestStartStoppedByStudent(t *testing.T) {
	for _, account := range []bool{false, true} {
		e := newStartEnv(t, "max")
		e.ops.loginFlow = func(ctx context.Context, srv server.Server, ui UI) (*LoginResult, error) {
			if account {
				e.ops.rememberAccount()
			}
			return nil, studentLeft("Вход на claude.ai не завершён: вкладка с браузером сервера закрыта")
		}
		ui := startTestUI{recUI: &recUI{confirm: true}}
		res, err := e.ops.Start(context.Background(), e.srv, ui)
		want := MissingAccount
		if account {
			want = MissingLogin
		}
		if err != nil || res.Missing != want {
			t.Fatalf("аккаунт=%v: res=%+v err=%v", account, res, err)
		}
		if strings.Contains(ui.text(), "нужна подписка") {
			t.Fatal("ушедшему ученику задан вопрос о подписке")
		}
		if !strings.Contains(ui.text(), "вкладка") {
			t.Fatalf("причина не сказана: %s", ui.text())
		}
	}
}

// К15, К48: этап остановился ошибкой — итог всё равно говорит, чего не
// хватает (по ошибке, статусу и запомненному аккаунту), и запоминается.
func TestStartMissingAfterStop(t *testing.T) {
	cases := []struct {
		name    string
		account bool  // аккаунт на claude.ai уже был
		loginIn bool  // Claude Code при этом вошёл
		err     error // чем кончился вход
		want    Missing
	}{
		{"сбой до входа на claude.ai", false, false, &Problem{What: "Не удалось открыть страницу в браузере сервера"}, MissingAccount},
		{"вход Claude Code не подтвердился", true, false, &Problem{What: "Claude Code не подтвердил вход"}, MissingLogin},
		{"Claude не пускает адрес", false, false, regionBlocked(&Problem{What: "страна закрыта"}), MissingRegion},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newStartEnv(t, "max")
			e.ops.loginFlow = func(ctx context.Context, srv server.Server, ui UI) (*LoginResult, error) {
				if c.account {
					e.ops.rememberAccount()
				}
				return nil, c.err
			}
			res, err := e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{}})
			if err == nil || res == nil || res.Ready || res.Missing != c.want {
				t.Fatalf("res=%+v err=%v, ждали %q", res, err, c.want)
			}
			if cfg, _ := e.ops.Store.Load(); cfg.ClaudeMissing != string(c.want) {
				t.Fatalf("запомнено %q", cfg.ClaudeMissing)
			}
		})
	}
	// Вошёл, но проверочный вопрос не прошёл — «вошёл, но не ответил».
	e := newStartEnv(t, "max")
	e.setLoggedIn(t, "max")
	fakeBin(t, e.srv, "claude", `case "$1" in
--version) echo "2.0.0 (Claude Code)" ;;
auth) echo '{"loggedIn": true, "email": "me@example.com", "subscriptionType": "max"}' ;;
-p) echo "Internal error"; exit 1 ;;
esac`)
	res, err := e.ops.Start(context.Background(), e.srv, startTestUI{recUI: &recUI{}})
	if err == nil || res == nil || res.Missing != MissingCheck {
		t.Fatalf("не ответил: res=%+v err=%v", res, err)
	}
}

// К45: на этапе «Подписка» — ссылка на инструкцию курса, если сборка её
// задала; без неё — общий текст.
func TestCourseGuideLink(t *testing.T) {
	old := CourseGuide
	t.Cleanup(func() { CourseGuide = old })
	for _, guide := range []string{"", "https://example.com/course/claude"} {
		CourseGuide = guide
		e := newStartEnv(t, "free")
		ui := startTestUI{recUI: &recUI{}}
		if _, err := e.ops.Start(context.Background(), e.srv, ui); err != nil {
			t.Fatal(err)
		}
		text := ui.text()
		if !strings.Contains(text, "в инструкции курса") {
			t.Fatalf("нет отсылки к инструкции: %s", text)
		}
		if guide != "" && !strings.Contains(text, guide) {
			t.Fatalf("ссылка не показана: %s", text)
		}
		if guide == "" && strings.Contains(text, "https://example.com") {
			t.Fatalf("ссылка без настройки: %s", text)
		}
	}
}
