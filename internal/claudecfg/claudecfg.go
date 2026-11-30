// Package claudecfg — что из папки Claude на компьютере переносится на сервер:
// скиллы, агенты, команды, стили вывода, общий CLAUDE.md и settings.json без
// прокси и без пунктов, которые ссылаются на файлы компьютера.
package claudecfg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Dirs — папки, которые переносятся целиком.
var Dirs = []string{"skills", "agents", "commands", "output-styles"}

// Files — отдельные файлы, которые переносятся как есть.
var Files = []string{"CLAUDE.md"}

// skipInside — что не переносится внутри папок скиллов и агентов.
var skipInside = map[string]bool{
	".git": true, "node_modules": true, "__pycache__": true, ".venv": true, "venv": true,
	".DS_Store": true, "Thumbs.db": true,
}

// File — файл для переноса.
type File struct {
	Rel   string // путь от папки Claude, через /
	Abs   string // путь на компьютере (уже после разворота ссылок)
	Size  int64
	Mode  fs.FileMode
	MTime int64
}

// Plan — что переносится и что пропущено.
type Plan struct {
	Files    []File
	Settings map[string]any // отфильтрованный settings.json; nil — файла нет
	Dropped  []string       // пропущенные пункты settings.json — для ученика
	Skipped  []string       // пропущенные файлы (битые ссылки и т. п.)
	Bytes    int64
}

// Build составляет план переноса из папки Claude.
func Build(claudeDir string) (*Plan, error) {
	p := &Plan{}
	for _, d := range Dirs {
		root := filepath.Join(claudeDir, d)
		if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := walk(p, root, d, map[string]bool{}); err != nil {
			return nil, err
		}
	}
	for _, f := range Files {
		abs := filepath.Join(claudeDir, f)
		info, err := os.Stat(abs)
		if err != nil {
			continue
		}
		if info.Mode().IsRegular() {
			p.add(File{Rel: f, Abs: abs, Size: info.Size(), Mode: info.Mode().Perm(), MTime: info.ModTime().Unix()})
		}
	}
	data, err := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var s map[string]any
		if err := json.Unmarshal(data, &s); err != nil {
			p.Dropped = append(p.Dropped, "settings.json — файл не разбирается, не перенесён")
		} else {
			p.Settings, p.Dropped = Filter(s)
		}
	}
	sort.Slice(p.Files, func(i, j int) bool { return p.Files[i].Rel < p.Files[j].Rel })
	return p, nil
}

func (p *Plan) add(f File) {
	p.Files = append(p.Files, f)
	p.Bytes += f.Size
}

// walk обходит папку, разворачивая ссылки (скилл часто лежит ссылкой на клон).
func walk(p *Plan, abs, rel string, seen map[string]bool) error {
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		p.Skipped = append(p.Skipped, rel+" — ссылка ведёт в никуда")
		return nil
	}
	if seen[real] {
		return nil
	}
	seen[real] = true
	defer delete(seen, real)
	entries, err := os.ReadDir(real)
	if err != nil {
		p.Skipped = append(p.Skipped, rel+" — папка не читается")
		return nil
	}
	for _, e := range entries {
		if skipInside[e.Name()] {
			continue
		}
		childAbs := filepath.Join(real, e.Name())
		childRel := rel + "/" + e.Name()
		info, err := os.Stat(childAbs) // через ссылку
		if err != nil {
			p.Skipped = append(p.Skipped, childRel+" — ссылка ведёт в никуда")
			continue
		}
		switch {
		case info.IsDir():
			if err := walk(p, childAbs, childRel, seen); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			p.add(File{Rel: childRel, Abs: childAbs, Size: info.Size(), Mode: info.Mode().Perm(), MTime: info.ModTime().Unix()})
		}
	}
	return nil
}

var proxyKeys = map[string]bool{"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true}

// envNever — переменные, которые на сервер не переносятся: данные входа и
// сторонний доступ к Claude (посредник, облако). На сервере Claude Code
// входит в аккаунт Claude сам.
var envNever = map[string]string{
	"ANTHROPIC_API_KEY":          "данные входа",
	"ANTHROPIC_AUTH_TOKEN":       "данные входа",
	"CLAUDE_CODE_OAUTH_TOKEN":    "данные входа",
	"ANTHROPIC_CUSTOM_HEADERS":   "данные входа",
	"AWS_BEARER_TOKEN_BEDROCK":   "данные входа",
	"AWS_ACCESS_KEY_ID":          "данные входа",
	"AWS_SECRET_ACCESS_KEY":      "данные входа",
	"AWS_SESSION_TOKEN":          "данные входа",
	"AWS_PROFILE":                "данные входа",
	"ANTHROPIC_BASE_URL":         "посредник API",
	"ANTHROPIC_BEDROCK_BASE_URL": "посредник API",
	"ANTHROPIC_VERTEX_BASE_URL":  "посредник API",
	"CLAUDE_CODE_USE_BEDROCK":    "доступ к Claude через облако",
	"CLAUDE_CODE_USE_VERTEX":     "доступ к Claude через облако",
	"CLAUDE_CODE_USE_FOUNDRY":    "доступ к Claude через облако",
}

// settingsNever — ключи settings.json, которые на сервер не переносятся.
var settingsNever = map[string]string{
	"apiKeyHelper":        "помощник ключа API (apiKeyHelper) — данные входа",
	"awsAuthRefresh":      "помощник входа в облако (awsAuthRefresh) — данные входа",
	"awsCredentialExport": "помощник входа в облако (awsCredentialExport) — данные входа",
	"mcpServers":          "серверы MCP (mcpServers)",
}

// localPath — строка ссылается на файл компьютера.
var localPath = regexp.MustCompile(`(?i)(^|[\s"'=(:,@])(~[/\\]|~$|\$\{?HOME\}?|%USERPROFILE%|%APPDATA%|%LOCALAPPDATA%|%HOMEPATH%|[a-z]:[\\/]|\\\\[^\\\s]+\\|/Users/|/Volumes/|/Applications/|/Library/|/System/|/private/|/opt/homebrew/)`)

// LooksLocal — строка ссылается на файл компьютера.
func LooksLocal(s string) bool { return localPath.MatchString(s) }

// Filter убирает из settings.json прокси и пункты со ссылками на файлы
// компьютера. Возвращает очищенные настройки и описание убранного.
func Filter(s map[string]any) (map[string]any, []string) {
	out := map[string]any{}
	var dropped []string
	keys := sortedKeys(s)
	for _, k := range keys {
		v := s[k]
		if why, ok := settingsNever[k]; ok {
			dropped = append(dropped, why)
			continue
		}
		switch k {
		case "env":
			env, ok := v.(map[string]any)
			if !ok {
				out[k] = v
				continue
			}
			clean := map[string]any{}
			for _, ek := range sortedKeys(env) {
				ev := env[ek]
				if proxyKeys[strings.ToUpper(ek)] {
					dropped = append(dropped, "настройка прокси "+ek)
					continue
				}
				if why, ok := envNever[strings.ToUpper(ek)]; ok {
					dropped = append(dropped, fmt.Sprintf("переменная %s — %s", ek, why))
					continue
				}
				if str, ok := ev.(string); ok && LooksLocal(str) {
					dropped = append(dropped, fmt.Sprintf("переменная %s — путь на компьютере", ek))
					continue
				}
				clean[ek] = ev
			}
			if len(clean) > 0 {
				out[k] = clean
			}
		case "hooks":
			hooks, d := filterHooks(v)
			dropped = append(dropped, d...)
			if hooks != nil {
				out[k] = hooks
			}
		case "statusLine":
			if containsLocal(v) {
				dropped = append(dropped, "строка состояния (statusLine) — запускает файл компьютера")
				continue
			}
			out[k] = v
		case "extraKnownMarketplaces":
			m, ok := v.(map[string]any)
			if !ok {
				out[k] = v
				continue
			}
			clean := map[string]any{}
			for _, name := range sortedKeys(m) {
				if containsLocal(m[name]) {
					dropped = append(dropped, "каталог плагинов "+name+" — папка на компьютере")
					continue
				}
				clean[name] = m[name]
			}
			if len(clean) > 0 {
				out[k] = clean
			}
		case "permissions":
			m, ok := v.(map[string]any)
			if !ok {
				out[k] = v
				continue
			}
			clean := map[string]any{}
			for _, pk := range sortedKeys(m) {
				arr, ok := m[pk].([]any)
				if !ok {
					if containsLocal(m[pk]) {
						dropped = append(dropped, fmt.Sprintf("permissions.%s — путь на компьютере", pk))
						continue
					}
					clean[pk] = m[pk]
					continue
				}
				var keep []any
				for _, item := range arr {
					if containsLocal(item) {
						dropped = append(dropped, fmt.Sprintf("разрешение %v — путь на компьютере", item))
						continue
					}
					keep = append(keep, item)
				}
				if keep == nil {
					keep = []any{}
				}
				clean[pk] = keep
			}
			out[k] = clean
		default:
			if containsLocal(v) {
				dropped = append(dropped, k+" — ссылается на файл компьютера")
				continue
			}
			out[k] = v
		}
	}
	return out, dropped
}

func filterHooks(v any) (any, []string) {
	events, ok := v.(map[string]any)
	if !ok {
		if containsLocal(v) {
			return nil, []string{"хуки — ссылаются на файлы компьютера"}
		}
		return v, nil
	}
	var dropped []string
	clean := map[string]any{}
	for _, ev := range sortedKeys(events) {
		groups, ok := events[ev].([]any)
		if !ok {
			continue
		}
		var keepGroups []any
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			if !ok {
				continue
			}
			hs, _ := gm["hooks"].([]any)
			var keepHooks []any
			for _, h := range hs {
				if containsLocal(h) {
					cmd := ""
					if hm, ok := h.(map[string]any); ok {
						cmd, _ = hm["command"].(string)
					}
					dropped = append(dropped, fmt.Sprintf("хук %s: %s — запускает файл компьютера", ev, shorten(cmd, 60)))
					continue
				}
				keepHooks = append(keepHooks, h)
			}
			if len(keepHooks) == 0 {
				continue
			}
			ng := map[string]any{}
			for k, v := range gm {
				ng[k] = v
			}
			ng["hooks"] = keepHooks
			keepGroups = append(keepGroups, ng)
		}
		if len(keepGroups) > 0 {
			clean[ev] = keepGroups
		}
	}
	if len(clean) == 0 {
		return nil, dropped
	}
	return clean, dropped
}

func containsLocal(v any) bool {
	switch t := v.(type) {
	case string:
		return LooksLocal(t)
	case map[string]any:
		for _, x := range t {
			if containsLocal(x) {
				return true
			}
		}
	case []any:
		for _, x := range t {
			if containsLocal(x) {
				return true
			}
		}
	}
	return false
}

// Merge сливает настройки компьютера в серверные: ключи компьютера
// добавляются и обновляются, серверные не удаляются; в массивах серверные
// элементы остаются, недостающие добавляются.
func Merge(server, local map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range server {
		out[k] = v
	}
	for k, lv := range local {
		sv, ok := out[k]
		if !ok {
			out[k] = lv
			continue
		}
		out[k] = mergeValue(sv, lv)
	}
	return out
}

func mergeValue(sv, lv any) any {
	switch l := lv.(type) {
	case map[string]any:
		if s, ok := sv.(map[string]any); ok {
			return Merge(s, l)
		}
	case []any:
		if s, ok := sv.([]any); ok {
			res := append([]any{}, s...)
			for _, item := range l {
				if !containsJSON(res, item) {
					res = append(res, item)
				}
			}
			return res
		}
	}
	return lv
}

func containsJSON(list []any, item any) bool {
	ib, _ := json.Marshal(item)
	for _, x := range list {
		xb, _ := json.Marshal(x)
		if bytes.Equal(ib, xb) {
			return true
		}
	}
	return false
}

// Marshal — настройки в виде файла settings.json.
func Marshal(s map[string]any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(s)
	return buf.Bytes()
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
