package ops

import (
	"context"
	"strings"
	"time"

	"claudebox/internal/server"
)

// verifyPrompt — короткий вопрос Claude на сервере. Ответ подтверждает разом
// вход, подписку и страну: только он значит, что Claude работает.
const verifyPrompt = "Ответь одним словом: готово"

var verifyWait = 3 * time.Minute

// VerifyClaude задаёт Claude на сервере настоящий короткий вопрос (от имени
// dev). nil — Claude ответил.
func (o *Ops) VerifyClaude(ctx context.Context, srv server.Server) error {
	vctx, cancel := context.WithTimeout(ctx, verifyWait)
	defer cancel()
	out, err := server.Output(vctx, srv, `export PATH="$HOME/.local/bin:$PATH"; cd "$HOME"
if command -v timeout >/dev/null 2>&1; then timeout 170 claude -p `+server.Quote(verifyPrompt)+` </dev/null 2>&1
else claude -p `+server.Quote(verifyPrompt)+` </dev/null 2>&1; fi`)
	answer := strings.TrimSpace(out)
	if err == nil && answer != "" {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	detail := answer
	if detail == "" && err != nil {
		detail = err.Error()
	}
	if vctx.Err() != nil {
		return &Problem{What: "Claude на сервере не ответил на проверочный вопрос за " + verifyWait.String(), Do: "повтори проверку: " + Cmd("login"), Detail: detail}
	}
	if NoSubscriptionText(answer) {
		return noSubscription(answer)
	}
	return &Problem{What: "Claude на сервере не ответил на проверочный вопрос", Do: verifyAdvice(answer), Detail: detail}
}

// verifyAdvice — что делать, по словам Claude Code в ответе.
func verifyAdvice(answer string) string {
	a := strings.ToLower(answer)
	switch {
	case containsAny(a, "subscription", "upgrade", "credit balance", "billing", "plan "):
		return "нужна подписка Claude Pro или Max; оформи её и продолжи: " + Cmd("start")
	case containsAny(a, "/login", "not logged in", "log in", "login", "oauth", "api key", "authentication", "401", "unauthorized"):
		return "войди в Claude заново: " + Cmd("login")
	case containsAny(a, "not available", "unsupported", "region", "country", "403", "forbidden"):
		return "Claude не пускает адрес этого сервера — выбери другую локацию или провайдера"
	}
	return "проверь, что не так: " + Cmd("check") + "; потом войди заново: " + Cmd("login")
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
