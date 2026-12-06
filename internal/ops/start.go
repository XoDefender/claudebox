package ops

import (
	"context"
	"net/url"

	"claudebox/internal/server"
)

// claudeUpgradePage — страница оформления подписки claude.ai.
const claudeUpgradePage = "https://claude.ai/upgrade"

// Missing — чего не хватает, чтобы Claude на сервере заработал.
type Missing string

const (
	MissingAccount      Missing = "account"      // аккаунта Claude ещё нет
	MissingSubscription Missing = "subscription" // нет подписки Pro или Max
	MissingLogin        Missing = "login"        // вход Claude Code не завершён
	MissingCheck        Missing = "check"        // Claude Code вошёл, но не ответил
)

// StartUI — что нужно этапам начала работы от вызывающего.
type StartUI interface {
	UI
	// Interruptible — контекст, который ученик может прервать (Ctrl+C):
	// прерванный этап — не ошибка, следующий claudebox start продолжит с него.
	Interruptible(ctx context.Context) (context.Context, context.CancelFunc)
	// Confirm — вопрос «да/нет», по умолчанию «нет».
	Confirm(question string) bool
	// ConfirmPaid — ученик оформил подписку и хочет проверить её сейчас
	// (Enter — да). Без терминала — нет.
	ConfirmPaid(question string) bool
}

// StartResult — итог начала работы.
type StartResult struct {
	Ready   bool    // Claude на сервере ответил на проверочный вопрос
	Account string  // аккаунт Claude
	Missing Missing // чего не хватает, если не Ready
}

// startRounds — сколько раз подряд можно пройти «подписка → вход заново»:
// ученик оплатил, а план всё ещё не тот — после этого лучше остановиться.
const startRounds = 3

// Start — от аккаунта Claude до работающего Claude на сервере. Этапы
// (аккаунт, подписка, вход Claude Code, проверка) выясняются заново при
// каждом запуске — по статусу Claude Code и запомненному аккаунту, — так
// что прерванный этап продолжается с того же места.
func (o *Ops) Start(ctx context.Context, srv server.Server, ui StartUI) (*StartResult, error) {
	return o.start(ctx, srv, ui, true)
}

// start — этапы начала работы. offer=false (установка): без подписки этап
// заканчивается сразу, страница оплаты не открывается и ответа не ждут.
func (o *Ops) start(ctx context.Context, srv server.Server, ui StartUI, offer bool) (*StartResult, error) {
	res, err := o.stages(ctx, srv, ui, offer)
	if res != nil {
		o.rememberSubscription(res)
	}
	return res, err
}

// rememberSubscription запоминает для строки над меню, кончилось ли дело
// отсутствием подписки.
func (o *Ops) rememberSubscription(res *StartResult) {
	cfg, err := o.Store.Load()
	if err != nil {
		return
	}
	no := !res.Ready && res.Missing == MissingSubscription
	if cfg.NoSubscription != no {
		cfg.NoSubscription = no
		_ = o.Store.Save(cfg)
	}
}

func (o *Ops) stages(ctx context.Context, srv server.Server, ui StartUI, offer bool) (*StartResult, error) {
	res := &StartResult{}
	for round := 0; round < startRounds; round++ {
		st := o.authState(ctx, srv)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !st.Installed {
			return nil, &Problem{What: "Claude Code на сервере не установлен", Do: "запусти " + Cmd("setup")}
		}

		needSub := false
		if !st.LoggedIn {
			lctx, cancel := ui.Interruptible(ctx)
			lr, err := o.login(lctx, srv, ui)
			cancel()
			switch {
			case err == nil:
				st = o.authState(ctx, srv)
				if res.Account = lr.Email; res.Account == "" {
					res.Account = st.Email
				}
			case ctx.Err() != nil:
				return nil, ctx.Err()
			case IsNoSubscription(err):
				needSub = true
			case lctx.Err() != nil:
				// Прерван: аккаунт или вход — с чего продолжать в следующий раз.
				if cfg, _ := o.Store.Load(); !cfg.ClaudeAccount {
					res.Missing = MissingAccount
					return res, nil
				}
				if ui.Confirm("Во вкладке написано, что нужна подписка Pro или Max?") {
					needSub = true
					break
				}
				res.Missing = MissingLogin
				return res, nil
			default:
				return nil, err
			}
		} else {
			res.Account = st.Email
		}
		if st.LoggedIn {
			o.rememberAccount()
		}

		if !needSub && st.Free() {
			needSub = true
		}
		if !needSub {
			ui.Note("Проверяю, что Claude на сервере отвечает…")
			err := o.VerifyClaude(ctx, srv)
			if err == nil {
				res.Ready, res.Missing = true, ""
				return res, nil
			}
			if !IsNoSubscription(err) {
				return nil, err
			}
			needSub = true
		}

		// Подписка: страница оформления в браузере сервера, оплата — из той
		// же страны, что регистрация и работа.
		if !offer {
			res.Missing = MissingSubscription
			return res, nil
		}
		paid, err := o.offerSubscription(ctx, srv, ui)
		if err != nil {
			return nil, err
		}
		if !paid {
			res.Missing = MissingSubscription
			return res, nil
		}
		// План Claude Code узнаёт при входе — входим заново.
		_, _ = server.Output(ctx, srv, `export PATH="$HOME/.local/bin:$PATH"; claude auth logout >/dev/null 2>&1 || true`)
	}
	res.Missing = MissingSubscription
	return res, &Problem{
		What:           "Подписка Claude Pro или Max на этом аккаунте так и не появилась",
		Do:             "проверь на claude.ai (Настройки → Подписка), что оплата прошла и аккаунт тот же, затем: " + Cmd("start"),
		NoSubscription: true,
	}
}

// setupStartUI — этапы начала работы внутри установки: оплату не ждут.
type setupStartUI struct{ SetupUI }

func (setupStartUI) ConfirmPaid(string) bool { return false }

// offerSubscription открывает страницу подписки claude.ai в браузере сервера
// и вкладку на компьютере, затем ждёт, пока ученик скажет, что оформил её.
// false — не сейчас.
func (o *Ops) offerSubscription(ctx context.Context, srv server.Server, ui StartUI) (bool, error) {
	ui.Warn("У аккаунта Claude нет подписки Pro или Max — без неё Claude Code не работает.")
	closePage, err := o.showPage(ctx, srv, ui, claudeUpgradePage)
	if err != nil {
		return false, err
	}
	defer closePage()
	ui.Note("Во вкладке открыта страница подписки Claude в браузере сервера. Оформи Pro или Max — оплата пойдёт из страны сервера (как оплатить — в инструкции курса).")
	return ui.ConfirmPaid("Подписка оформлена — проверить?"), nil
}

// showInServerBrowser открывает страницу в браузере сервера и вкладку с этим
// браузером на компьютере. closePage закрывает туннель и останавливает браузер.
func (o *Ops) showInServerBrowser(ctx context.Context, srv server.Server, ui UI, page string) (func(), error) {
	b, err := o.StartBrowser(ctx, srv, ui)
	if err != nil {
		return nil, err
	}
	if _, err := server.Output(ctx, srv, browserHelper+` open `+server.Quote(url.QueryEscape(page))); err != nil {
		b.Close()
		return nil, problem("Не удалось открыть страницу в браузере сервера", "повтори: "+Cmd("start"), err)
	}
	if err := o.Desktop.OpenURL(b.URL); err != nil {
		ui.Warn("Открой в браузере компьютера: " + b.URL)
	}
	ui.Note("Вкладка с браузером сервера: " + b.URL)
	return func() { b.Close() }, nil
}
