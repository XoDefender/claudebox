package ops

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// К46: Claude готов, только когда настоящий запрос к нему на сервере получил
// ответ.
func TestVerifyClaude(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name, script string
		ok           bool
		advice       string
	}{
		{"ответил", `[ "$1" = -p ] && echo "Готово"`, true, ""},
		{"пустой ответ", `exit 0`, false, Cmd("check")},
		{"вход истёк", `echo "Invalid API key · Please run /login" >&2; exit 1`, false, "войди в Claude заново"},
		{"страна закрыта", `echo "API Error: 403 forbidden: Request not allowed" ; exit 1`, false, "локацию сервера"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t)
			fakeBin(t, e.srv, "claude", c.script)
			err := e.ops.VerifyClaude(ctx, e.srv)
			if c.ok {
				if err != nil {
					t.Fatalf("ответ есть, а проверка не прошла: %v", err)
				}
				return
			}
			var p *Problem
			if !errors.As(err, &p) || IsNoSubscription(err) || !strings.Contains(p.What, "не ответил") || !strings.Contains(p.Do, c.advice) {
				t.Fatalf("ждали «не ответил» с советом %q, получили %v", c.advice, err)
			}
		})
	}
}

// Без подписки Claude Code отвечает отказом — это этап «Подписка», а не сбой.
func TestVerifyClaudeNoSubscription(t *testing.T) {
	for _, msg := range []string{
		"Claude Max or Pro is required to connect to Claude Code",
		"Claude Code requires a Claude Pro or Max subscription",
	} {
		e := newTestEnv(t)
		fakeBin(t, e.srv, "claude", `echo "`+msg+`"; exit 1`)
		err := e.ops.VerifyClaude(context.Background(), e.srv)
		if !IsNoSubscription(err) {
			t.Fatalf("%q: ждали «нет подписки», получили %v", msg, err)
		}
		var p *Problem
		errors.As(err, &p)
		if !strings.Contains(p.Do, Cmd("start")) {
			t.Fatalf("нет команды продолжения: %q", p.Do)
		}
	}
}

func TestParseAuthPlan(t *testing.T) {
	free := ParseAuth(map[string]string{"claude_version": "2", "auth_status": `{"loggedIn": true, "authMethod": "claude.ai", "subscriptionType": "free"}`})
	if !free.Free() || free.Plan != "free" {
		t.Fatalf("бесплатный план не узнан: %+v", free)
	}
	max := ParseAuth(map[string]string{"claude_version": "2", "auth_status": `{"loggedIn": true, "subscriptionType": "max", "planTier": "max_5x"}`})
	if max.Free() || max.Plan != "max" {
		t.Fatalf("max: %+v", max)
	}
	unknown := ParseAuth(map[string]string{"claude_version": "2", "auth_status": `{"loggedIn": true}`})
	if unknown.Free() {
		t.Fatal("план не назван — это ещё не «нет подписки»")
	}
}
