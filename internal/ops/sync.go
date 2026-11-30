package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"claudebox/internal/claudecfg"
	"claudebox/internal/pack"
	"claudebox/internal/scripts"
	"claudebox/internal/server"
)

// SyncResult — итог переноса настройки Claude.
type SyncResult struct {
	Files    int      // сколько файлов перенесено
	Groups   []string // что перенесено: «скиллы: 12» …
	Settings bool     // settings.json слит с серверным
	Dropped  []string // что из settings.json не перенесено и почему
	Skipped  []string // файлы, которые не перенесены (битые ссылки)
	Warnings []string
}

// NotTransferred — что не переносится никогда.
const NotTransferred = "данные входа, история и сессии, кэши, projects/, серверы MCP"

// SyncClaude переносит настройку Claude с компьютера на сервер: скиллы,
// агенты, команды, стили вывода, общий CLAUDE.md и settings.json. Файлы
// заменяются по имени, на сервере ничего не удаляется; settings.json
// сливается с серверным.
func (o *Ops) SyncClaude(ctx context.Context, srv server.Server) (*SyncResult, error) {
	plan, err := claudecfg.Build(o.ClaudeDir)
	if err != nil {
		return nil, fmt.Errorf("папка Claude на компьютере не читается: %w", err)
	}
	res := &SyncResult{Dropped: plan.Dropped, Skipped: plan.Skipped, Files: len(plan.Files)}
	counts := map[string]int{}
	for _, f := range plan.Files {
		top := strings.SplitN(f.Rel, "/", 2)[0]
		counts[top]++
	}
	labels := []struct{ key, label string }{
		{"skills", "скиллы"}, {"agents", "агенты"}, {"commands", "команды"}, {"output-styles", "стили вывода"}, {"CLAUDE.md", "общий CLAUDE.md"},
	}
	for _, l := range labels {
		if n := counts[l.key]; n > 0 {
			if l.key == "CLAUDE.md" {
				res.Groups = append(res.Groups, l.label)
			} else {
				res.Groups = append(res.Groups, fmt.Sprintf("%s: %d файл(ов)", l.label, n))
			}
		}
	}

	if len(plan.Files) > 0 {
		files := make([]pack.Entry, 0, len(plan.Files))
		for _, f := range plan.Files {
			files = append(files, pack.Entry{Rel: f.Rel, Abs: f.Abs, Size: f.Size, Mode: f.Mode, MTime: f.MTime})
		}
		var out, errb bytes.Buffer
		err, werr := sendPlan(ctx, srv, "bash -c "+server.Quote(scripts.ReceiveClaude)+" claudebox-receive", pack.FromFiles(files), nil, &out, &errb)
		if werr != nil {
			return nil, fmt.Errorf("файлы настройки Claude: %w", werr)
		}
		if err != nil || !hasEvent(out.String(), "done") {
			return nil, fmt.Errorf("перенос прерван, повтори его: %v %s", err, strings.TrimSpace(errb.String()))
		}
	}

	if plan.Settings != nil {
		cur, err := server.Output(ctx, srv, `cat "$HOME/.claude/settings.json" 2>/dev/null || true`)
		if err != nil {
			return nil, err
		}
		serverSettings := map[string]any{}
		if strings.TrimSpace(cur) != "" {
			if err := json.Unmarshal([]byte(cur), &serverSettings); err != nil {
				res.Warnings = append(res.Warnings, "settings.json на сервере не разбирается — не тронут; настройки компьютера не слиты")
				return res, nil
			}
		}
		merged := claudecfg.Merge(serverSettings, plan.Settings)
		data := claudecfg.Marshal(merged)
		if !jsonEqual([]byte(cur), data) {
			script := `mkdir -p "$HOME/.claude" && f="$HOME/.claude/settings.json" && { [ ! -f "$f" ] || cp "$f" "$f.claudebox.bak"; } && cat > "$f.claudebox-tmp" && mv "$f.claudebox-tmp" "$f"`
			if _, err := server.OutputIn(ctx, srv, script, bytes.NewReader(data)); err != nil {
				return nil, fmt.Errorf("settings.json на сервере: %w", err)
			}
		}
		res.Settings = true
	}
	return res, nil
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return bytes.Equal(ax, by)
}

// ReportSync показывает итог переноса настройки Claude.
func ReportSync(ui UI, r *SyncResult) {
	if r.Files == 0 && !r.Settings {
		ui.Info("На компьютере нет настройки Claude для переноса (папка ~/.claude пуста) — переносить нечего")
	} else {
		what := strings.Join(r.Groups, ", ")
		if r.Settings {
			if what != "" {
				what += ", "
			}
			what += "settings.json (слит с серверным)"
		}
		ui.Info("Перенесено: " + what)
	}
	for _, d := range r.Dropped {
		ui.Warn("не перенесено: " + d)
	}
	for _, s := range r.Skipped {
		ui.Warn("пропущено: " + s)
	}
	for _, w := range r.Warnings {
		ui.Warn(w)
	}
	ui.Note("Не переносятся никогда: " + NotTransferred + ".")
}
