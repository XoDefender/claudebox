package ops

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"claudebox/internal/config"
	"claudebox/internal/scripts"
	"claudebox/internal/server"
	"claudebox/internal/vscode"
)

// Facts — факты о сервере (вывод facts.sh).
type Facts map[string]string

// ServerFacts собирает факты о сервере. quick — только для строки над меню.
func ServerFacts(ctx context.Context, srv server.Server, quick bool) (Facts, error) {
	mode := "full"
	if quick {
		mode = "quick"
	}
	out, err := server.Output(ctx, srv, "bash -c "+server.Quote(scripts.Facts)+" claudebox-facts "+mode)
	if err != nil {
		return nil, err
	}
	return Facts(scanKV(out)), nil
}

// Header — строка над меню: сервер, страна глазами Claude, аккаунт.
type Header struct {
	Addr    string
	Country string // «Германия (DE)»
	Account string
	Online  bool
	Err     error
	// Missing — чего не хватает, чтобы Claude заработал (по статусу Claude
	// Code и данным программы, без проверочного вопроса); "" — вошёл.
	Missing Missing
}

// Status — данные для строки над меню.
func (o *Ops) Status(ctx context.Context) Header {
	cfg, _ := o.Store.Load()
	h := Header{Addr: HostOf(cfg.Addr)}
	if cfg.Addr == "" {
		h.Err = ErrNotSetUp
		return h
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	srv, err := o.Connect(cctx)
	if err != nil {
		h.Err = err
		return h
	}
	defer srv.Close()
	h.Online = true
	f, err := ServerFacts(cctx, srv, true)
	if err != nil {
		h.Err = err
		return h
	}
	h.Country = CountryName(traceLoc(f["trace"]))
	st := ParseAuth(map[string]string(f))
	if st.LoggedIn {
		h.Account = st.Email
		if h.Account == "" {
			h.Account = "вошёл"
		}
	}
	h.Missing = missingForHeader(st, cfg)
	return h
}

// missingForHeader — чего не хватает, по статусу Claude Code и запомненному итогу
// последних этапов (статус не знает, отвечает ли Claude: подписку без плана
// в статусе, страну и ответ на проверочный вопрос помнит программа).
func missingForHeader(st AuthState, cfg config.Config) Missing {
	last := Missing(cfg.ClaudeMissing)
	if st.LoggedIn {
		if st.FreePlan() {
			return MissingSubscription
		}
		switch last {
		case MissingSubscription, MissingCheck, MissingRegion:
			return last
		}
		return ""
	}
	switch {
	case last == MissingSubscription, last == MissingRegion:
		return last
	case cfg.ClaudeAccount:
		return MissingLogin
	}
	return MissingAccount
}

// CheckItem — пункт проверки.
type CheckItem struct {
	Name string
	OK   bool
	Warn bool // работает, но есть замечание
	Text string
	Fix  string // что сделать
}

// Check — проверка по пунктам: связь с сервером, Claude установлен и вошёл,
// страна глазами Claude, память и место на сервере, VS Code с расширениями.
// У каждой проблемы — что сделать.
func (o *Ops) Check(ctx context.Context) []CheckItem {
	cfg, _ := o.Store.Load()
	var items []CheckItem
	if cfg.Addr == "" {
		return []CheckItem{{Name: "Связь с сервером", Text: "claudebox на этом компьютере ещё не настроен", Fix: "запусти " + Cmd("setup")}}
	}
	srv, err := o.Connect(ctx)
	if err != nil {
		items = append(items, problemItem("Связь с сервером", err))
		return append(items, o.localItems(ctx, nil)...)
	}
	defer srv.Close()
	start := time.Now()
	_, _ = server.Output(ctx, srv, "true")
	rtt := time.Since(start)
	f, err := ServerFacts(ctx, srv, false)
	if err != nil {
		items = append(items, CheckItem{Name: "Связь с сервером", Text: "сервер отвечает, но проверка на нём не выполнилась: " + err.Error(), Fix: "запусти " + Cmd("setup")})
		return append(items, o.localItems(ctx, nil)...)
	}
	items = append(items, CheckItem{Name: "Связь с сервером", OK: true, Text: fmt.Sprintf("%s, вход по ключу, отклик %d мс", HostOf(cfg.Addr), rtt.Milliseconds())})
	items = append(items, Verdicts(f)...)
	return append(items, o.localItems(ctx, f)...)
}

// Verdicts — вердикты по фактам с сервера.
func Verdicts(f Facts) []CheckItem {
	var items []CheckItem
	st := ParseAuth(map[string]string(f))
	switch {
	case !st.Installed:
		items = append(items, CheckItem{Name: "Claude Code", Text: "не установлен на сервере", Fix: "запусти " + Cmd("setup")})
	case !st.LoggedIn:
		items = append(items, CheckItem{Name: "Claude Code", Text: st.Version + " установлен, но не вошёл в аккаунт", Fix: Cmd("login")})
	default:
		items = append(items, CheckItem{Name: "Claude Code", OK: true, Text: st.Version + ", вошёл" + AccountSuffix(st.Email)})
	}

	reach := reachOf(f)
	loc := reach.Country
	switch {
	case reach.Blocked != "":
		where := CountryName(loc)
		if where == "" {
			where = "Страна не определена"
		}
		items = append(items, CheckItem{Name: "Страна глазами Claude", Text: where + " — " + reachMessage(reach.Blocked), Fix: "смени локацию сервера или провайдера: нужна страна, где Claude доступен (Германия, Нидерланды, Финляндия)"})
	case loc == "":
		items = append(items, CheckItem{Name: "Страна глазами Claude", Text: "сервер не смог открыть claude.ai", Fix: "проверь, что у сервера есть интернет; если claude.ai недоступен с него — смени локацию или провайдера"})
	default:
		items = append(items, CheckItem{Name: "Страна глазами Claude", OK: true, Text: CountryName(loc)})
	}

	if mem := fields(f["mem"]); len(mem) >= 2 {
		total, avail := mem[0]*1024, mem[1]*1024
		it := CheckItem{Name: "Память", OK: true, Text: fmt.Sprintf("%s, свободно %s", FormatBytes(total), FormatBytes(avail))}
		switch {
		case total < int64(minMemMB)<<20:
			it.Warn = true
			it.Text += " — меньше 8 ГБ"
			it.Fix = RecommendedServer
		case avail < 1<<30:
			it.Warn = true
			it.Text += " — почти не осталось"
			it.Fix = "закрой лишние долгие задачи и браузер на сервере или перезапусти сервер в панели провайдера"
		}
		items = append(items, it)
	} else {
		items = append(items, CheckItem{Name: "Память", Text: "не удалось узнать", Fix: "запусти " + Cmd("check") + " ещё раз"})
	}

	if disk := fields(f["disk"]); len(disk) >= 2 {
		total, free := disk[0]*1024, disk[1]*1024
		it := CheckItem{Name: "Место на сервере", OK: true, Text: fmt.Sprintf("свободно %s из %s", FormatBytes(free), FormatBytes(total))}
		if free < 10<<30 {
			it.Warn = true
			it.Text += " — мало"
			it.Fix = "удали ненужные проекты и образы Docker (docker system prune) или увеличь диск в панели провайдера"
		}
		items = append(items, it)
	} else {
		items = append(items, CheckItem{Name: "Место на сервере", Text: "не удалось узнать", Fix: "запусти " + Cmd("check") + " ещё раз"})
	}

	if lost := strings.Fields(f["kept_lost"]); len(lost) > 0 {
		var compose, run []string
		for _, pp := range lost {
			port, proto, _ := strings.Cut(pp, "/")
			binding := fmt.Sprintf("0.0.0.0:%s:%s/%s", port, port, proto)
			compose = append(compose, `"`+binding+`"`)
			run = append(run, "-p "+binding)
		}
		items = append(items, CheckItem{
			Name: "Службы, открытые до установки", OK: true, Warn: true,
			Text: strings.Join(lost, ", ") + " теперь слушает только на сервере — снаружи недоступно",
			Fix: "если это контейнер Docker (например, VPN), пересоздай его с адресом 0.0.0.0: в docker compose — ports: " +
				strings.Join(compose, ", ") + "; в docker run — " + strings.Join(run, " "),
		})
	}

	tools := CheckItem{Name: "Инструменты на сервере", OK: true, Text: "git, docker, node/npm, tmux, ffmpeg, python3"}
	if miss := strings.TrimSpace(f["missing_tools"]); miss != "" {
		tools = CheckItem{Name: "Инструменты на сервере", Text: "нет: " + miss, Fix: "запусти " + Cmd("setup") + " — он доставит недостающее"}
	} else if f["docker_ok"] != "1" {
		tools = CheckItem{Name: "Инструменты на сервере", Text: "docker не работает без sudo у пользователя dev", Fix: "запусти " + Cmd("setup")}
	}
	items = append(items, tools)
	return items
}

func fields(s string) []int64 {
	var out []int64
	for _, x := range strings.Fields(s) {
		n, err := strconv.ParseInt(x, 10, 64)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

// problemItem — пункт проверки из ошибки: что случилось, первая строка
// подробностей и что сделать.
func problemItem(name string, err error) CheckItem {
	it := CheckItem{Name: name, Text: err.Error()}
	var p *Problem
	if errors.As(err, &p) {
		it.Text, it.Fix = p.What, p.Do
		if p.Detail != "" {
			it.Text += " (" + firstLine(p.Detail) + ")"
		}
	}
	return it
}

// localItems — VS Code с расширениями и системный ssh.
func (o *Ops) localItems(ctx context.Context, f Facts) []CheckItem {
	if o.Desktop == nil {
		return nil
	}
	var items []CheckItem
	if err := o.SystemSSHWorks(ctx); err != nil {
		items = append(items, problemItem("ssh claudebox на компьютере", err))
	} else {
		items = append(items, CheckItem{Name: "ssh claudebox на компьютере", OK: true, Text: "входит без пароля"})
	}

	cli, ok := o.Desktop.FindCode()
	if !ok {
		return append(items, CheckItem{Name: "VS Code", Text: "не установлен", Fix: "запусти " + Cmd("setup") + " — он поставит VS Code"})
	}
	var problems, fixes []string
	exts, err := o.Desktop.RunCode(ctx, cli, "--list-extensions")
	if err != nil || !strings.Contains(strings.ToLower(exts), vscode.RemoteSSH) {
		problems = append(problems, "нет расширения Remote-SSH")
		fixes = append(fixes, Cmd("setup"))
	}
	if _, _, err := vscode.ApplyFile(o.Desktop.CodeSettingsPath(), vscode.UserManual); err != nil {
		problems = append(problems, "настройки VS Code не разбираются")
		fixes = append(fixes, "исправь "+o.Desktop.CodeSettingsPath()+" или допиши руками: "+vscode.UserManual)
	} else if settingsMissing(o.Desktop.CodeSettingsPath()) {
		problems = append(problems, "в настройках нет записей claudebox")
		fixes = append(fixes, Cmd("setup"))
	}
	if f != nil && f["vscode_ext"] == "" {
		problems = append(problems, "расширение Claude Code ещё не на сервере")
		fixes = append(fixes, "открой проект: "+Cmd("open")+" — VS Code поставит его сам")
	}
	if len(problems) == 0 {
		text := "Remote-SSH на компьютере"
		if f != nil {
			text += ", Claude Code на сервере (" + f["vscode_ext"] + ")"
		}
		return append(items, CheckItem{Name: "VS Code", OK: true, Text: text})
	}
	return append(items, CheckItem{Name: "VS Code", Text: strings.Join(problems, "; "), Fix: strings.Join(uniq(fixes), "; ")})
}

// settingsMissing — в настройках VS Code нет записей claudebox.
func settingsMissing(path string) bool {
	data, err := readFile(path)
	if err != nil {
		return true
	}
	_, changed, err := vscode.Apply(data, vscode.UserEdits()...)
	return err == nil && changed
}

func uniq(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
