package ops

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"claudebox/internal/config"
)

func setupClaudeDir(t *testing.T, e *testEnv) string {
	t.Helper()
	cd := e.ops.ClaudeDir
	write(t, filepath.Join(cd, "skills", "a", "SKILL.md"), "skill a\n")
	write(t, filepath.Join(cd, "skills", "a", "scripts", "run.py"), "print(1)\n")
	write(t, filepath.Join(cd, "skills", "a", "node_modules", "x.js"), "junk\n")
	// Скилл ссылкой на клон в другом месте — переносится содержимое.
	outside := filepath.Join(e.computer, "repo", "skill-b")
	write(t, filepath.Join(outside, "SKILL.md"), "skill b\n")
	if err := os.Symlink(outside, filepath.Join(cd, "skills", "b")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(e.computer, "nowhere"), filepath.Join(cd, "skills", "broken")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(cd, "agents", "reviewer.md"), "agent\n")
	write(t, filepath.Join(cd, "commands", "ship.md"), "command\n")
	write(t, filepath.Join(cd, "output-styles", "short.md"), "style\n")
	write(t, filepath.Join(cd, "CLAUDE.md"), "# мои правила\n")
	// Не переносится.
	write(t, filepath.Join(cd, ".credentials.json"), `{"secret":1}`)
	write(t, filepath.Join(cd, "history.jsonl"), "{}\n")
	write(t, filepath.Join(cd, "projects", "-Users-me-app", "s.jsonl"), "{}\n")
	write(t, filepath.Join(cd, "todos", "t.json"), "[]")
	write(t, filepath.Join(cd, "plugins", "x", "p.json"), "{}")
	write(t, filepath.Join(e.computer, ".claude.json"), `{"mcpServers":{"local":{"command":"/Users/me/bin/mcp"}}}`)
	settings := map[string]any{
		"model": "opus",
		"env": map[string]any{
			"HTTPS_PROXY":         "http://127.0.0.1:1080",
			"http_proxy":          "http://127.0.0.1:1080",
			"NO_PROXY":            "localhost",
			"ALL_PROXY":           "socks5://127.0.0.1:1080",
			"NODE_EXTRA_CA_CERTS": "/Users/me/ca.pem",
			"DISABLE_TELEMETRY":   "1",
		},
		"hooks": map[string]any{
			"PostToolUse": []any{
				map[string]any{"matcher": "Edit", "hooks": []any{
					map[string]any{"type": "command", "command": "npx prettier --write"},
					map[string]any{"type": "command", "command": "~/.claude/hooks/lint.sh"},
				}},
			},
			"Stop": []any{
				map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "/Users/me/bin/notify"}}},
			},
		},
		"statusLine": map[string]any{"type": "command", "command": "bash /Users/me/.claude/statusline.sh"},
		"permissions": map[string]any{
			"allow": []any{"Bash(npm run test:*)", "Read(/Users/me/notes/**)"},
		},
		"apiKeyHelper": `C:\Users\me\key.cmd`,
	}
	b, _ := json.MarshalIndent(settings, "", "  ")
	write(t, filepath.Join(cd, "settings.json"), string(b))
	return cd
}

// К20, К21: что переносится, что нет, слияние settings.json, ничего не удаляется.
func TestSyncClaude(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	setupClaudeDir(t, e)
	srvClaude := filepath.Join(e.srv.Home, ".claude")
	write(t, filepath.Join(srvClaude, "settings.json"), `{"serverOnly": true, "model": "sonnet", "env": {"SERVER_VAR": "1"}, "permissions": {"allow": ["Bash(ls)"]}}`)
	write(t, filepath.Join(srvClaude, "skills", "server-skill", "SKILL.md"), "server\n")
	write(t, filepath.Join(srvClaude, ".credentials.json"), `{"server":"login"}`)

	res, err := e.ops.SyncClaude(ctx, e.srv)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"skills/a/SKILL.md", "skills/a/scripts/run.py", "skills/b/SKILL.md", "agents/reviewer.md",
		"commands/ship.md", "output-styles/short.md", "CLAUDE.md", "skills/server-skill/SKILL.md"} {
		if !exists(filepath.Join(srvClaude, f)) {
			t.Errorf("на сервере нет %s", f)
		}
	}
	for _, f := range []string{"history.jsonl", "projects", "todos", "plugins", "skills/a/node_modules", "skills/broken"} {
		if exists(filepath.Join(srvClaude, f)) {
			t.Errorf("на сервер попало %s", f)
		}
	}
	if exists(filepath.Join(e.srv.Home, ".claude.json")) {
		t.Error("на сервер попал ~/.claude.json с серверами MCP")
	}
	if got := read(t, filepath.Join(srvClaude, ".credentials.json")); got != `{"server":"login"}` {
		t.Errorf("данные входа на сервере изменены: %s", got)
	}

	var merged map[string]any
	if err := json.Unmarshal([]byte(read(t, filepath.Join(srvClaude, "settings.json"))), &merged); err != nil {
		t.Fatal(err)
	}
	if merged["serverOnly"] != true || merged["model"] != "opus" {
		t.Errorf("слияние ключей: %v", merged)
	}
	env := merged["env"].(map[string]any)
	if env["SERVER_VAR"] != "1" || env["DISABLE_TELEMETRY"] != "1" {
		t.Errorf("env: %v", env)
	}
	for _, k := range []string{"HTTPS_PROXY", "http_proxy", "NO_PROXY", "ALL_PROXY", "NODE_EXTRA_CA_CERTS"} {
		if _, ok := env[k]; ok {
			t.Errorf("перенесено %s", k)
		}
	}
	if _, ok := merged["statusLine"]; ok {
		t.Error("перенесена строка состояния с путём компьютера")
	}
	if _, ok := merged["apiKeyHelper"]; ok {
		t.Error("перенесён apiKeyHelper с путём компьютера")
	}
	hooks, _ := json.Marshal(merged["hooks"])
	if !strings.Contains(string(hooks), "prettier") || strings.Contains(string(hooks), "lint.sh") || strings.Contains(string(hooks), "notify") || strings.Contains(string(hooks), "Stop") {
		t.Errorf("хуки: %s", hooks)
	}
	allow, _ := json.Marshal(merged["permissions"])
	if !strings.Contains(string(allow), "Bash(ls)") || !strings.Contains(string(allow), "npm run test") || strings.Contains(string(allow), "/Users/me") {
		t.Errorf("разрешения: %s", allow)
	}
	dropped := strings.Join(res.Dropped, "\n")
	for _, want := range []string{"HTTPS_PROXY", "lint.sh", "notify", "строка состояния", "NODE_EXTRA_CA_CERTS", "apiKeyHelper", "Read(/Users/me/notes/**)"} {
		if !strings.Contains(dropped, want) {
			t.Errorf("в списке пропущенного нет %q:\n%s", want, dropped)
		}
	}
	if !strings.Contains(strings.Join(res.Skipped, "\n"), "skills/broken") {
		t.Errorf("битая ссылка не названа: %v", res.Skipped)
	}

	// К21: повторный перенос добавляет и обновляет, ничего не удаляет.
	write(t, filepath.Join(e.ops.ClaudeDir, "skills", "a", "SKILL.md"), "skill a v2\n")
	write(t, filepath.Join(e.ops.ClaudeDir, "skills", "c", "SKILL.md"), "skill c\n")
	os.RemoveAll(filepath.Join(e.ops.ClaudeDir, "agents"))
	write(t, filepath.Join(srvClaude, "settings.json"), `{"serverOnly": true, "addedOnServer": 5}`)
	if _, err := e.ops.SyncClaude(ctx, e.srv); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(srvClaude, "skills", "a", "SKILL.md")); got != "skill a v2\n" {
		t.Errorf("скилл не обновлён: %q", got)
	}
	for _, f := range []string{"skills/c/SKILL.md", "agents/reviewer.md", "skills/server-skill/SKILL.md"} {
		if !exists(filepath.Join(srvClaude, f)) {
			t.Errorf("после повторного переноса нет %s", f)
		}
	}
	merged = nil
	json.Unmarshal([]byte(read(t, filepath.Join(srvClaude, "settings.json"))), &merged)
	if merged["addedOnServer"] != float64(5) || merged["model"] != "opus" {
		t.Errorf("повторное слияние: %v", merged)
	}
}

// Пустая папка Claude — переносить нечего, ошибки нет.
func TestSyncClaudeEmpty(t *testing.T) {
	e := newTestEnv(t)
	res, err := e.ops.SyncClaude(context.Background(), e.srv)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 0 || res.Settings {
		t.Fatalf("%+v", res)
	}
}

// К20/К21: настройка Claude переносится при первой настройке сервера;
// повторная настройка и второй компьютер серверную не трогают.
func TestSetupClaudeConfigOnlyFirstTime(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	write(t, filepath.Join(e.ops.ClaudeDir, "CLAUDE.md"), "# с компьютера\n")
	onServer := filepath.Join(e.srv.Home, ".claude", "CLAUDE.md")

	second := config.Config{Addr: "x:22"}
	e.ops.setupClaudeConfig(ctx, e.srv, &second, &recUI{})
	if exists(onServer) {
		t.Fatal("второй компьютер перенёс настройку")
	}

	cfg := config.Config{Addr: "x:22", Primary: true}
	e.ops.setupClaudeConfig(ctx, e.srv, &cfg, &recUI{})
	if read(t, onServer) != "# с компьютера\n" || !cfg.ClaudeSynced {
		t.Fatalf("первая настройка не перенесла: %v", cfg)
	}
	if saved, _ := e.ops.Store.Load(); !saved.ClaudeSynced {
		t.Fatal("отметка о переносе не сохранена")
	}

	write(t, onServer, "# новее, на сервере\n")
	ui := &recUI{}
	e.ops.setupClaudeConfig(ctx, e.srv, &cfg, ui)
	if read(t, onServer) != "# новее, на сервере\n" {
		t.Fatal("повторная настройка затёрла серверную настройку")
	}
	if !strings.Contains(strings.Join(ui.lines, "\n"), "Перенести: "+Cmd("sync-claude")) {
		t.Fatalf("нет готовой команды переноса: %v", ui.lines)
	}

	// Из меню перенос работает как раньше.
	if _, err := e.ops.SyncClaude(ctx, e.srv); err != nil || read(t, onServer) != "# с компьютера\n" {
		t.Fatalf("перенос из меню: %v", err)
	}
}
