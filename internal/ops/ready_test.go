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
		{"нет подписки", `echo "Claude Code requires a Claude Pro or Max subscription" ; exit 1`, false, "подписка Claude Pro или Max"},
		{"страна закрыта", `echo "API Error: 403 forbidden: Request not allowed" ; exit 1`, false, "другую локацию"},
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
			if !errors.As(err, &p) || !strings.Contains(p.What, "не ответил") || !strings.Contains(p.Do, c.advice) {
				t.Fatalf("ждали «не ответил» с советом %q, получили %v", c.advice, err)
			}
		})
	}
}
