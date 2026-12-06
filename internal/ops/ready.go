package ops

import (
	"context"
	"fmt"
	"strings"
	"time"

	"claudebox/internal/server"
)

// verifyPrompt — короткий вопрос Claude на сервере. Ответ подтверждает разом
// вход, подписку и страну: только он значит, что Claude работает.
const verifyPrompt = "Ответь одним словом: готово"

// verifyAnswers — ответ на verifyPrompt: последняя непустая строка вывода
// целиком, без знаков препинания и разметки («Готово.», «**готово**»; на
// случай ответа по-английски — «Ready», «Done»). Слово внутри отказа или
// ошибки («not ready», «Claude не готов…») ответом не считается.
var verifyAnswers = map[string]bool{"готово": true, "готов": true, "ready": true, "done": true}

// answered — в выводе claude -p ответ на проверочный вопрос.
func answered(out string) bool {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := strings.ToLower(strings.TrimSpace(lines[len(lines)-1]))
	return verifyAnswers[strings.Trim(last, " .!*_`\"'«»")]
}

var verifyWait = 3 * time.Minute

// VerifyClaude задаёт Claude на сервере настоящий короткий вопрос (от имени
// dev). nil — Claude ответил. Итог запоминается для строки над меню.
func (o *Ops) VerifyClaude(ctx context.Context, srv server.Server, ui UI) error {
	ui.Note("Проверяю, что Claude на сервере отвечает…")
	err := verifyClaude(ctx, srv)
	if ctx.Err() == nil {
		o.rememberMissing(missingAfterVerify(err))
	}
	return err
}

// missingAfterVerify — чего не хватает по итогу проверочного вопроса.
func missingAfterVerify(err error) Missing {
	if err == nil {
		return ""
	}
	if m := stopMissing(err); m != "" {
		return m
	}
	return MissingCheck
}

func verifyClaude(ctx context.Context, srv server.Server) error {
	vctx, cancel := context.WithTimeout(ctx, verifyWait)
	defer cancel()
	// Сервер обрывает claude чуть раньше, чем программа перестаёт ждать.
	limit := fmt.Sprint(int((verifyWait - 10*time.Second).Seconds()))
	out, err := server.Output(vctx, srv, claudeOnPath+`; cd "$HOME"
if command -v timeout >/dev/null 2>&1; then timeout `+limit+` claude -p `+server.Quote(verifyPrompt)+` </dev/null 2>&1
else claude -p `+server.Quote(verifyPrompt)+` </dev/null 2>&1; fi`)
	answer := strings.TrimSpace(out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Отказ без подписки — первым и при любом коде выхода.
	if NoSubscriptionText(answer) {
		return noSubscription(answer)
	}
	if err == nil && answered(answer) {
		return nil
	}
	detail := answer
	if detail == "" && err != nil {
		detail = err.Error()
	}
	if vctx.Err() != nil {
		return &Problem{What: fmt.Sprintf("Claude на сервере не ответил на проверочный вопрос за %d мин.", int(verifyWait.Minutes())), Do: "повтори проверку: " + Cmd("start"), Detail: detail}
	}
	a := strings.ToLower(answer)
	switch {
	case containsAny(a, "/login", "not logged in", "log in", "login", "oauth", "api key", "authentication", "401", "unauthorized"):
		return &Problem{What: "Claude на сервере не ответил на проверочный вопрос: вход Claude Code не действует", Do: "войди в Claude заново: " + Cmd("login"), Detail: detail}
	case containsAny(a, "not available", "unsupported", "region", "country", "403", "forbidden"):
		return regionBlocked(&Problem{What: "Claude на сервере не ответил на проверочный вопрос: Claude не пускает адрес этого сервера", Do: regionAdvice, Detail: detail})
	}
	return &Problem{What: "Claude на сервере не ответил на проверочный вопрос", Do: "проверь, что не так: " + Cmd("check") + "; потом повтори: " + Cmd("start"), Detail: detail}
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
