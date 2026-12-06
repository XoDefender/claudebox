package ops

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"claudebox/internal/scripts"
	"claudebox/internal/server"
	"claudebox/internal/vscode"
)

// К29: список проектов и пустой список.
func TestProjectsListAndEmpty(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	names, err := e.ops.Projects(ctx, e.srv)
	if err != nil || len(names) != 0 {
		t.Fatalf("пустой сервер: %v %v", names, err)
	}
	err = e.ops.OpenProject(ctx, e.srv, "x")
	if !errors.Is(err, ErrNoProjects) {
		t.Fatalf("ждали ErrNoProjects, получили %v", err)
	}
	if !strings.Contains(ErrNoProjects.What, "перенеси первый") {
		t.Fatal(ErrNoProjects.What)
	}
	for _, d := range []string{"beta", "Alpha", "мой проект", ".hidden"} {
		os.MkdirAll(filepath.Join(e.srv.Home, "projects", d), 0o755)
	}
	write(t, filepath.Join(e.srv.Home, "projects", "file.txt"), "x")
	names, err = e.ops.Projects(ctx, e.srv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, "|") != "Alpha|beta|мой проект" {
		t.Fatalf("проекты: %v", names)
	}
	if err := e.ops.OpenProject(ctx, e.srv, "мой проект"); err != nil {
		t.Fatal(err)
	}
	last := e.desk.codeCalls[len(e.desk.codeCalls)-1]
	want := []string{"--remote", "ssh-remote+claudebox", filepath.Join(e.srv.Home, "projects", "мой проект")}
	if strings.Join(last, "|") != strings.Join(want, "|") {
		t.Fatalf("VS Code открыт с %v, ждали %v", last, want)
	}
	var p *Problem
	if err := e.ops.OpenProject(ctx, e.srv, "нет такого"); !errors.As(err, &p) {
		t.Fatalf("ждали Problem, получили %v", err)
	}
}

// Имя сессии долгой задачи — по папке, в допустимых для tmux символах.
func TestSessionName(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	cases := map[string]string{
		"my-app":       "my-app",
		"My App.v2":    "My-App-v2",
		"a:b.c":        "a-b-c",
		"  spaced  ":   "spaced",
		"under_score1": "under_score1",
	}
	for in, want := range cases {
		got, err := e.ops.SessionName(ctx, e.srv, in)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%q → %q, ждали %q", in, got, want)
		}
	}
	a, _ := e.ops.SessionName(ctx, e.srv, "Проект")
	b, _ := e.ops.SessionName(ctx, e.srv, "Задача")
	a2, _ := e.ops.SessionName(ctx, e.srv, "Проект")
	if a == b || a != a2 || !strings.HasPrefix(a, "project-") {
		t.Errorf("русские имена: %q %q %q", a, b, a2)
	}
	c, _ := e.ops.SessionName(ctx, e.srv, "Сайт shop")
	if !strings.HasPrefix(c, "shop-") || strings.ContainsAny(c, ".: ") {
		t.Errorf("смешанное имя: %q", c)
	}
}

// К30, К32: «Долгая задача» открывает терминал с ssh claudebox и командой
// сессии; та же команда стоит в профиле терминала VS Code.
func TestLongTaskOpensTerminalWithSession(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	os.MkdirAll(filepath.Join(e.srv.Home, "projects", "Мой сайт"), 0o755)
	name, err := e.ops.LongTask(ctx, e.srv, "Мой сайт")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, "project-") {
		t.Errorf("имя сессии %q", name)
	}
	if len(e.desk.terminals) != 1 {
		t.Fatalf("терминалы: %v", e.desk.terminals)
	}
	got := e.desk.terminals[0]
	b64 := base64.StdEncoding.EncodeToString([]byte("Мой сайт"))
	if got != "Claude — Мой сайт|~/.claudebox/bin/claudebox-session --b64 "+b64 {
		t.Fatalf("терминал: %q", got)
	}
	if _, err := e.ops.LongTask(ctx, e.srv, "нет"); err == nil {
		t.Fatal("ждали ошибку для несуществующего проекта")
	}
	e.desk.noSSH = true
	if _, err := e.ops.LongTask(ctx, e.srv, "Мой сайт"); err == nil || !strings.Contains(err.Error(), "OpenSSH") {
		t.Fatalf("без ssh: %v", err)
	}
}

// Вспомогательная команда сессии: подключение к той же сессии tmux по папке
// проекта, в том числе изнутри подпапки (терминал VS Code).
func TestSessionHelperAttachesToProjectSession(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	if err := ensureHelpers(ctx, e.srv); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(e.srv.Home, "tmux.log")
	fakeBin(t, e.srv, "tmux", `echo "$*" >> "`+log+`"
case "$1" in has-session) [ -f "`+filepath.Join(e.srv.Home, "has")+`" ] ;; esac
exit ${PIPESTATUS:-0}`)
	proj := filepath.Join(e.srv.Home, "projects", "my app")
	os.MkdirAll(filepath.Join(proj, "src", "deep"), 0o755)
	helper := filepath.Join(e.srv.Home, ".claudebox", "bin", "claudebox-session")

	if _, err := server.Output(ctx, e.srv, server.Quote(helper)+" --b64 "+base64.StdEncoding.EncodeToString([]byte("my app"))); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.srv.Home, "has"), "")
	if _, err := server.Output(ctx, e.srv, "cd "+server.Quote(filepath.Join(proj, "src", "deep"))+" && "+server.Quote(helper)); err != nil {
		t.Fatal(err)
	}
	got := read(t, log)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 5 {
		t.Fatalf("tmux: %q", got)
	}
	if !strings.HasPrefix(lines[1], "new-session -d -s my-app -c "+proj) || lines[2] != "attach-session -t =my-app" {
		t.Errorf("создание сессии: %q", lines[:3])
	}
	if lines[3] != "has-session -t =my-app" || lines[4] != "attach-session -t =my-app" {
		t.Errorf("подключение из подпапки: %q", lines[3:])
	}
	if out, err := server.Output(ctx, e.srv, server.Quote(helper)+" нет-такого"); err == nil {
		t.Fatalf("ждали ошибку: %s", out)
	}
}

// К37: «Добавить компьютер» принимает только открытый ключ и не дублирует.
func TestAddComputer(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl claudebox-laptop"
	ak := filepath.Join(e.srv.Home, ".ssh", "authorized_keys")
	write(t, ak, "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQDx old") // без перевода строки в конце

	for _, bad := range []string{
		"", "привет", "ssh-ed25519", "ssh-ed25519 notbase64!!!",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n-----END OPENSSH PRIVATE KEY-----",
		`command="rm -rf /" ` + key,
		key + "\n" + key,
		"ssh-dss AAAAB3NzaC1kc3MAAACBAP",
	} {
		if _, _, err := e.ops.AddComputer(ctx, e.srv, bad); err == nil {
			t.Errorf("принята строка %q", bad)
		}
	}
	added, _, err := e.ops.AddComputer(ctx, e.srv, "  "+key+"  ")
	if err != nil || !added {
		t.Fatalf("added=%v err=%v", added, err)
	}
	added, _, err = e.ops.AddComputer(ctx, e.srv, key)
	if err != nil || added {
		t.Fatalf("повтор: added=%v err=%v", added, err)
	}
	added, _, err = e.ops.AddComputer(ctx, e.srv, ConsoleCommand(strings.Replace(key, "claudebox-laptop", "other-comment", 1)))
	if err != nil || added {
		t.Fatalf("та же строка в виде команды консоли: added=%v err=%v", added, err)
	}
	// Команду для подключённого компьютера вставили целиком в вопрос «Добавить
	// компьютер» — ключ тот же.
	added, _, err = e.ops.AddComputer(ctx, e.srv, AddComputerCommand(key))
	if err != nil || added {
		t.Fatalf("та же строка в виде команды add-computer: added=%v err=%v", added, err)
	}
	got := read(t, ak)
	if strings.Count(got, "AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl") != 1 {
		t.Fatalf("ключ записан не один раз:\n%s", got)
	}
	if !strings.HasPrefix(got, "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQDx old\nssh-ed25519 ") {
		t.Fatalf("authorized_keys:\n%s", got)
	}
	if info, _ := os.Stat(ak); info.Mode().Perm() != 0o600 {
		t.Errorf("права authorized_keys %v", info.Mode().Perm())
	}
}

// Вспомогательные команды и настройки tmux ставятся один раз и не дублируются.
func TestEnsureHelpersIdempotent(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	write(t, filepath.Join(e.srv.Home, ".tmux.conf"), "set -g status-left 'mine'")
	for i := 0; i < 2; i++ {
		if err := ensureHelpers(ctx, e.srv); err != nil {
			t.Fatal(err)
		}
	}
	conf := read(t, filepath.Join(e.srv.Home, ".tmux.conf"))
	if strings.Count(conf, "set -g mouse on") != 1 || !strings.HasPrefix(conf, "set -g status-left 'mine'\n") {
		t.Fatalf(".tmux.conf:\n%s", conf)
	}
	if got := strings.TrimSpace(read(t, filepath.Join(e.srv.Home, ".claudebox", "helpers.sum"))); got != scripts.HelpersSum() {
		t.Fatalf("helpers.sum %q", got)
	}
	info, err := os.Stat(filepath.Join(e.srv.Home, ".claudebox", "bin", "claudebox-session"))
	if err != nil || info.Mode()&0o100 == 0 {
		t.Fatalf("claudebox-session: %v %v", info, err)
	}
}

// К32: профиль терминала «Claude — долгая задача» в настройках машины на
// сервере; чужие настройки и комментарии целы.
func TestMachineSettingsProfile(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	path := filepath.Join(e.srv.Home, ".vscode-server", "data", "Machine", "settings.json")
	write(t, path, "{\n\t// моё\n\t\"editor.fontSize\": 14,\n}\n")
	sp := SessionPath(e.srv.Home)
	for i := 0; i < 2; i++ {
		if err := writeMachineSettings(ctx, e.srv, sp); err != nil {
			t.Fatal(err)
		}
	}
	got := read(t, path)
	if !strings.Contains(got, "// моё") || !strings.Contains(got, `"editor.fontSize": 14`) {
		t.Fatalf("чужое потеряно:\n%s", got)
	}
	if strings.Count(got, vscode.SessionProfile) != 1 || !strings.Contains(got, sp) {
		t.Fatalf("профиль:\n%s", got)
	}
	if !exists(path + ".claudebox.bak") {
		t.Error("нет резервной копии")
	}
}

// К39: «Проверить» по ответам сервера.
func TestCheckThroughServer(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	meminfo := filepath.Join(e.srv.Home, "meminfo")
	write(t, meminfo, "MemTotal:       16000000 kB\nMemAvailable:   9000000 kB\nSwapTotal: 4000000 kB\n")
	e.srv.Env = append(e.srv.Env, "CLAUDEBOX_MEMINFO="+meminfo)
	fakeBin(t, e.srv, "claude", `case "$1" in
--version) echo "2.3.4 (Claude Code)" ;;
auth) echo '{"loggedIn": true, "email": "me@example.com"}' ;;
esac`)
	fakeBin(t, e.srv, "curl", `for a in "$@"; do
case "$a" in
*cdn-cgi/trace) printf 'fl=1\nip=203.0.113.10\nloc=DE\n'; exit 0 ;;
*api.anthropic.com/*) printf '{"type":"error","error":{"type":"authentication_error","message":"x-api-key header is required"}}\n401'; exit 0 ;;
esac
done`)
	for _, tool := range []string{"docker", "node", "npm", "tmux", "ffmpeg"} {
		fakeBin(t, e.srv, tool, "exit 0")
	}
	os.MkdirAll(filepath.Join(e.srv.Home, ".vscode-server", "extensions", "anthropic.claude-code-2.3.4"), 0o755)
	if err := os.WriteFile(e.desk.settings, nil, 0o644); err != nil {
		os.MkdirAll(filepath.Dir(e.desk.settings), 0o755)
	}
	vscode.ApplyFile(e.desk.settings, "", vscode.UserEdits()...)

	items := e.ops.Check(ctx)
	byName := map[string]CheckItem{}
	for _, it := range items {
		byName[it.Name] = it
	}
	for _, name := range []string{"Связь с сервером", "Claude Code", "Страна глазами Claude", "Память", "Место на сервере", "Инструменты на сервере", "ssh claudebox на компьютере", "VS Code"} {
		it, ok := byName[name]
		if !ok {
			t.Errorf("нет пункта %q", name)
			continue
		}
		if !it.OK || it.Warn {
			t.Errorf("%s: %+v", name, it)
		}
	}
	if !strings.Contains(byName["Страна глазами Claude"].Text, "Германия") || !strings.Contains(byName["Claude Code"].Text, "me@example.com") {
		t.Errorf("%+v %+v", byName["Страна глазами Claude"], byName["Claude Code"])
	}

	// Строка над меню: быстрые факты — вход по файлу данных входа и аккаунт
	// из ~/.claude.json.
	write(t, filepath.Join(e.srv.Home, ".claude", ".credentials.json"), `{"claudeAiOauth":{}}`)
	write(t, filepath.Join(e.srv.Home, ".claude.json"), `{"oauthAccount": {"emailAddress": "me@example.com"}}`)
	h := e.ops.Status(ctx)
	if h.Country != "Германия (DE)" || h.Account != "me@example.com" || h.Addr != "203.0.113.10" {
		t.Errorf("строка над меню: %+v", h)
	}
}

// К39: вердикты по разным ответам сервера — у каждой проблемы есть «что сделать».
func TestVerdicts(t *testing.T) {
	base := func() Facts {
		return Facts{
			"claude_version": "2.3.4", "auth_status": `{"loggedIn": true, "email": "a@b.c"}`,
			"trace": "loc=NL", "reach": "401 authentication_error", "mem": "16000000 9000000 0", "disk": "200000000 150000000",
			"missing_tools": "", "docker_ok": "1",
		}
	}
	find := func(items []CheckItem, name string) CheckItem {
		for _, it := range items {
			if it.Name == name {
				return it
			}
		}
		t.Fatalf("нет пункта %s", name)
		return CheckItem{}
	}
	cases := []struct {
		name   string
		mod    func(Facts)
		item   string
		ok     bool
		warn   bool
		substr string
	}{
		{"всё хорошо", func(Facts) {}, "Claude Code", true, false, "a@b.c"},
		{"не установлен", func(f Facts) { f["claude_version"] = "" }, "Claude Code", false, false, "не установлен"},
		{"не вошёл", func(f Facts) { f["auth_status"] = `{"loggedIn": false}`; f["credentials"] = "0" }, "Claude Code", false, false, "не вошёл"},
		{"регион", func(f Facts) { f["reach"] = "403 forbidden" }, "Страна глазами Claude", false, false, "не пускает"},
		{"cloudflare", func(f Facts) { f["reach"] = "403 " }, "Страна глазами Claude", false, false, "Cloudflare"},
		{"Россия", func(f Facts) { f["trace"] = "loc=RU" }, "Страна глазами Claude", false, false, "Россия"},
		{"нет связи с claude.ai", func(f Facts) { f["trace"] = "" }, "Страна глазами Claude", false, false, "не смог"},
		{"мало памяти", func(f Facts) { f["mem"] = "4000000 3000000 0" }, "Память", true, true, "меньше 8 ГБ"},
		{"память кончается", func(f Facts) { f["mem"] = "16000000 500000 0" }, "Память", true, true, "почти не осталось"},
		{"мало места", func(f Facts) { f["disk"] = "100000000 5000000" }, "Место на сервере", true, true, "мало"},
		{"нет инструментов", func(f Facts) { f["missing_tools"] = "ffmpeg tmux" }, "Инструменты на сервере", false, false, "ffmpeg"},
		{"docker без sudo", func(f Facts) { f["docker_ok"] = "0" }, "Инструменты на сервере", false, false, "docker"},
		{"VPN закрылся после пересоздания", func(f Facts) { f["kept_lost"] = "51820/udp 8443/tcp" }, "Службы, открытые до установки", true, true, "51820/udp, 8443/tcp"},
	}
	for _, c := range cases {
		f := base()
		c.mod(f)
		it := find(Verdicts(f), c.item)
		if it.OK != c.ok || it.Warn != c.warn || !strings.Contains(it.Text, c.substr) {
			t.Errorf("%s: %+v", c.name, it)
		}
		if (!it.OK || it.Warn) && it.Fix == "" {
			t.Errorf("%s: нет «что сделать»", c.name)
		}
	}
	f := base()
	f["kept_lost"] = "51820/udp 8443/tcp"
	it := find(Verdicts(f), "Службы, открытые до установки")
	for _, want := range []string{"0.0.0.0:51820:51820/udp", "0.0.0.0:8443:8443/tcp"} {
		if !strings.Contains(it.Fix, want) {
			t.Errorf("в «что сделать» нет %s: %s", want, it.Fix)
		}
	}
}

// К18: окно VS Code без проекта открывается в папке проектов на сервере —
// по данным программы, без связи с сервером.
func TestOpenServerWindow(t *testing.T) {
	e := newTestEnv(t)
	cfg, _ := e.ops.Store.Load()
	cfg.Home = "/home/dev"
	if err := e.ops.Store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if err := e.ops.OpenServerWindow(context.Background()); err != nil {
		t.Fatal(err)
	}
	last := e.desk.codeCalls[len(e.desk.codeCalls)-1]
	if got := strings.Join(last, " "); !strings.Contains(got, "ssh-remote+claudebox") || !strings.HasSuffix(got, "/home/dev/projects") {
		t.Fatalf("VS Code открыт так: %q", got)
	}
}
