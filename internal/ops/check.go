package ops

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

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
}

// Status — данные для строки над меню.
func (o *Ops) Status(ctx context.Context) Header {
	cfg, _ := o.Store.Load()
	h := Header{Addr: hostOf(cfg.Addr)}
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
	return h
}

// CheckItem — пункт проверки.
type CheckItem struct {
	Name string
	OK   bool
	Warn bool // работает, но есть замечание
	Text string
	Fix  string // что сделать
}

// LocalFacts — факты о компьютере для проверки.
type LocalFacts struct {
	CodeFound     bool
	RemoteSSH     bool
	CodeErr       string
	SettingsOK    bool
	SettingsErr   string
	SSHClient     bool
	SSHWorks      bool
	SSHErr        string
	DesktopSystem string
}

// Check — проверка по пунктам: связь с сервером, Claude установлен и вошёл,
// страна глазами Claude, память и место на сервере, VS Code с расширениями.
// У каждой проблемы — что сделать.
func (o *Ops) Check(ctx context.Context) []CheckItem {
	cfg, _ := o.Store.Load()
	var items []CheckItem
	if cfg.Addr == "" {
		return []CheckItem{{Name: "Связь с сервером", Text: "claudebox на этом компьютере ещё не настроен", Fix: "запусти claudebox setup"}}
	}
	srv, err := o.Connect(ctx)
	if err != nil {
		it := CheckItem{Name: "Связь с сервером", Text: err.Error()}
		if p, ok := err.(*Problem); ok {
			it.Text, it.Fix = p.What, p.Do
		}
		items = append(items, it)
		return append(items, o.localItems(ctx, nil)...)
	}
	defer srv.Close()
	start := time.Now()
	_, _ = server.Output(ctx, srv, "true")
	rtt := time.Since(start)
	f, err := ServerFacts(ctx, srv, false)
	if err != nil {
		items = append(items, CheckItem{Name: "Связь с сервером", Text: "сервер отвечает, но проверка на нём не выполнилась: " + err.Error(), Fix: "запусти claudebox setup"})
		return append(items, o.localItems(ctx, nil)...)
	}
	items = append(items, CheckItem{Name: "Связь с сервером", OK: true, Text: fmt.Sprintf("%s, вход по ключу, отклик %d мс", hostOf(cfg.Addr), rtt.Milliseconds())})
	items = append(items, Verdicts(f)...)
	return append(items, o.localItems(ctx, f)...)
}

// Verdicts — вердикты по фактам с сервера.
func Verdicts(f Facts) []CheckItem {
	var items []CheckItem
	st := ParseAuth(map[string]string(f))
	switch {
	case !st.Installed:
		items = append(items, CheckItem{Name: "Claude Code", Text: "не установлен на сервере", Fix: "запусти claudebox setup"})
	case !st.LoggedIn:
		items = append(items, CheckItem{Name: "Claude Code", Text: st.Version + " установлен, но не вошёл в аккаунт", Fix: "claudebox → «Войти в Claude» (claudebox login)"})
	default:
		items = append(items, CheckItem{Name: "Claude Code", OK: true, Text: st.Version + ", вошёл" + accountSuffix(st.Email)})
	}

	loc := traceLoc(f["trace"])
	reach := ParseReach(f["reach"])
	switch {
	case reach.Blocked != "":
		items = append(items, CheckItem{Name: "Страна глазами Claude", Text: CountryName(loc) + " — " + reachMessage(reach.Blocked), Fix: "смени локацию сервера или провайдера"})
	case loc == "":
		items = append(items, CheckItem{Name: "Страна глазами Claude", Text: "сервер не смог открыть claude.ai", Fix: "проверь, что у сервера есть интернет; если claude.ai недоступен с него — смени локацию или провайдера"})
	case loc == "RU" || loc == "BY" || loc == "CN" || loc == "IR":
		items = append(items, CheckItem{Name: "Страна глазами Claude", Text: CountryName(loc) + " — Claude здесь недоступен", Fix: "нужен сервер в стране, где Claude доступен (Германия, Нидерланды, Финляндия)"})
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
		items = append(items, CheckItem{Name: "Память", Text: "не удалось узнать", Fix: "запусти claudebox check ещё раз"})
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
		items = append(items, CheckItem{Name: "Место на сервере", Text: "не удалось узнать", Fix: "запусти claudebox check ещё раз"})
	}

	tools := CheckItem{Name: "Инструменты на сервере", OK: true, Text: "git, docker, node/npm, tmux, ffmpeg, python3"}
	if miss := strings.TrimSpace(f["missing_tools"]); miss != "" {
		tools = CheckItem{Name: "Инструменты на сервере", Text: "нет: " + miss, Fix: "запусти claudebox setup — он доставит недостающее"}
	} else if f["docker_ok"] != "1" {
		tools = CheckItem{Name: "Инструменты на сервере", Text: "docker не работает без sudo у пользователя dev", Fix: "запусти claudebox setup"}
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

// localItems — VS Code с расширениями и системный ssh.
func (o *Ops) localItems(ctx context.Context, f Facts) []CheckItem {
	if o.Desktop == nil {
		return nil
	}
	var items []CheckItem
	if err := o.SystemSSHWorks(ctx); err != nil {
		it := CheckItem{Name: "ssh claudebox на компьютере", Text: err.Error()}
		if p, ok := err.(*Problem); ok {
			it.Text, it.Fix = p.What, p.Do
			if p.Detail != "" {
				it.Text += " (" + firstLine(p.Detail) + ")"
			}
			if it.Fix == "запусти claudebox check; подробности ниже" {
				it.Fix = "запусти claudebox setup — он перепишет вход и ключ"
			}
		}
		items = append(items, it)
	} else {
		items = append(items, CheckItem{Name: "ssh claudebox на компьютере", OK: true, Text: "входит без пароля"})
	}

	cli, ok := o.Desktop.FindCode()
	if !ok {
		return append(items, CheckItem{Name: "VS Code", Text: "не установлен", Fix: "запусти claudebox setup — он поставит VS Code"})
	}
	var problems, fixes []string
	exts, err := o.Desktop.RunCode(ctx, cli, "--list-extensions")
	if err != nil || !strings.Contains(strings.ToLower(exts), vscode.RemoteSSH) {
		problems = append(problems, "нет расширения Remote-SSH")
		fixes = append(fixes, "claudebox setup")
	}
	if _, _, err := vscode.ApplyFile(o.Desktop.CodeSettingsPath(), vscode.UserManual); err != nil {
		problems = append(problems, "настройки VS Code не разбираются")
		fixes = append(fixes, "исправь "+o.Desktop.CodeSettingsPath()+" или допиши руками: "+vscode.UserManual)
	} else if changed := settingsMissing(o.Desktop.CodeSettingsPath()); changed {
		problems = append(problems, "в настройках нет записей claudebox")
		fixes = append(fixes, "claudebox setup")
	}
	if f != nil && f["vscode_ext"] == "" {
		problems = append(problems, "расширение Claude Code ещё не на сервере")
		fixes = append(fixes, "открой проект: claudebox open — VS Code поставит его сам")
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
