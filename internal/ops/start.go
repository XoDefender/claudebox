package ops

import (
	"context"

	"claudebox/internal/config"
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
	MissingRegion       Missing = "region"       // Claude не пускает адрес сервера
)

// StartUI — что нужно этапам начала работы от вызывающего.
type StartUI interface {
	UI
	// Interruptible — контекст, который ученик может прервать (Ctrl+C):
	// прерванный этап — не ошибка, следующий claudebox start продолжит с него.
	Interruptible(ctx context.Context) (context.Context, context.CancelFunc)
	// Confirm — вопрос «да/нет», по умолчанию «нет».
	Confirm(question string) bool
}

// PaidUI — вызывающий, который может подождать оплаты подписки: страница
// оплаты открыта в браузере сервера, пока ученик не скажет «оплатил» или
// «позже» (claudebox start и установка в терминале). Без него этап без
// подписки кончается сразу.
type PaidUI interface {
	// ConfirmPaid — ученик оформил подписку и хочет проверить её сейчас.
	ConfirmPaid(question string) bool
}

// StartResult — итог начала работы. Есть и при ошибке этапа (кроме отмены
// всей команды): Missing тогда говорит, чего не хватает.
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
	res, err := o.walkStages(ctx, srv, ui)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if res == nil {
		res = &StartResult{}
	}
	if err != nil && res.Missing == "" {
		res.Ready = false
		res.Missing = o.missingAfterStop(ctx, srv, err)
	}
	o.rememberMissing(res.Missing)
	return res, err
}

// missingAfterStop — чего не хватает, когда этап остановился ошибкой: по
// самой остановке, статусу Claude Code и запомненному аккаунту.
func (o *Ops) missingAfterStop(ctx context.Context, srv server.Server, err error) Missing {
	if m := stopMissing(err); m != "" {
		return m
	}
	if o.authState(ctx, srv).LoggedIn {
		return MissingCheck
	}
	if cfg, _ := o.Store.Load(); !cfg.ClaudeAccount {
		return MissingAccount
	}
	return MissingLogin
}

// rememberMissing запоминает для строки над меню, чего не хватало в
// последний раз ("" — Claude ответил).
func (o *Ops) rememberMissing(m Missing) {
	o.updateConfig(func(c *config.Config) bool {
		changed := c.ClaudeMissing != string(m)
		c.ClaudeMissing = string(m)
		return changed
	})
}

// walkStages проходит этапы по порядку: аккаунт и вход Claude Code,
// подписка, проверочный вопрос.
func (o *Ops) walkStages(ctx context.Context, srv server.Server, ui StartUI) (*StartResult, error) {
	res := &StartResult{}
	for round := 0; round < startRounds; round++ {
		st := o.authState(ctx, srv)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !st.Installed {
			return nil, &Problem{What: "Claude Code на сервере не установлен", Do: "запусти " + Cmd("setup")}
		}

		// Уже известно, что подписки нет, — сначала страница оплаты: вход
		// Claude Code без подписки всё равно откажет. Только в первом круге:
		// после оплаты — вход.
		cfg, _ := o.Store.Load()
		needSub := round == 0 && !st.LoggedIn && cfg.ClaudeAccount && Missing(cfg.ClaudeMissing) == MissingSubscription
		if needSub {
			ui.Note("В прошлый раз у аккаунта Claude не было подписки — сначала страница её оформления.")
		} else if !st.LoggedIn {
			lctx, cancel := ui.Interruptible(ctx)
			lr, err := o.loginFlow(lctx, srv, ui)
			interrupted := lctx.Err() != nil // до cancel: после него контекст отменён всегда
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
			case interrupted, IsStopped(err):
				// Прерван (Ctrl+C) или ученик ушёл (закрыл вкладку, долго не
				// возвращался) — не ошибка: аккаунт или вход, с чего продолжать.
				if !interrupted {
					ui.Warn(err.Error())
				}
				if cfg, _ := o.Store.Load(); !cfg.ClaudeAccount {
					res.Missing = MissingAccount
					return res, nil
				}
				// Ctrl+C мог нажать тот, кто увидел во вкладке «нужна подписка».
				if interrupted && ui.Confirm("Во вкладке написано, что нужна подписка Pro или Max?") {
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

		if !needSub && st.FreePlan() {
			needSub = true
		}
		if !needSub {
			err := o.VerifyClaude(ctx, srv, ui)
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
		payer, waits := ui.(PaidUI)
		if !waits {
			res.Missing = MissingSubscription
			return res, nil
		}
		paid, err := o.offerSubscription(ctx, srv, ui, payer)
		if err != nil {
			return nil, err
		}
		if !paid {
			res.Missing = MissingSubscription
			return res, nil
		}
		// План Claude Code узнаёт при входе — входим заново.
		_, _ = server.Output(ctx, srv, claudeOnPath+`; claude auth logout >/dev/null 2>&1 || true`)
	}
	res.Missing = MissingSubscription
	return res, &StageStop{Missing: MissingSubscription, Problem: &Problem{
		What: "Подписка Claude Pro или Max на этом аккаунте так и не появилась",
		Do:   "проверь на claude.ai (Настройки → Подписка), что оплата прошла и аккаунт тот же, затем: " + Cmd("start"),
	}}
}

// offerSubscription открывает страницу подписки claude.ai в браузере сервера
// и вкладку на компьютере, затем ждёт, пока ученик скажет, что оформил её.
// false — не сейчас.
func (o *Ops) offerSubscription(ctx context.Context, srv server.Server, ui StartUI, payer PaidUI) (bool, error) {
	ui.Warn("У аккаунта Claude нет подписки Pro или Max — без неё Claude Code не работает.")
	closePage, err := o.openServerPage(ctx, srv, ui, claudeUpgradePage)
	if err != nil {
		return false, err
	}
	defer closePage()
	ui.Note("Во вкладке открыта страница подписки Claude в браузере сервера: оформи Pro или Max — оплата пойдёт из страны сервера (" + courseGuideNote("как оплатить") + "). Вкладка открыта, пока программа ждёт ответа ниже: оплатил — Enter; оформишь позже — «н», тогда потом: " + Cmd("start"))
	return payer.ConfirmPaid("Подписка оформлена — проверить?"), nil
}

// showInServerBrowser открывает страницу в браузере сервера и вкладку с этим
// браузером на компьютере. closePage закрывает туннель и останавливает браузер.
func (o *Ops) showInServerBrowser(ctx context.Context, srv server.Server, ui UI, page string) (func(), error) {
	b, err := o.StartBrowser(ctx, srv, ui)
	if err != nil {
		return nil, err
	}
	if err := openInServerBrowser(ctx, srv, page); err != nil {
		b.Close()
		return nil, err
	}
	o.openTab(b, ui)
	ui.Note("Вкладка с браузером сервера: " + b.URL)
	return func() { b.Close() }, nil
}
