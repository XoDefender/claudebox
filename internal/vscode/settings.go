// Package vscode — правка настроек VS Code (JSON с комментариями) без потери
// комментариев и чужих ключей: свои ключи claudebox дописываются или
// обновляются, всё остальное остаётся как было.
package vscode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tailscale/hujson"

	"claudebox/internal/sshkeys"
)

const (
	// RemoteSSH — расширение Remote-SSH (ставится на компьютер).
	RemoteSSH = "ms-vscode-remote.remote-ssh"
	// ClaudeCode — расширение Claude Code (ставится на сервер).
	ClaudeCode = "anthropic.claude-code"
	// HostAlias — имя сервера в ~/.ssh/config.
	HostAlias = sshkeys.Alias
	// SessionProfile — имя профиля терминала долгой задачи.
	SessionProfile = "Claude — долгая задача"
)

// UnparsableError — файл настроек не разбирается, и claudebox его не трогает.
type UnparsableError struct {
	Path   string
	Err    error
	Manual string // что дописать руками
}

func (e *UnparsableError) Error() string {
	return fmt.Sprintf("файл настроек %s не разбирается (%v)", e.Path, e.Err)
}

// Edit — одна правка корневого объекта настроек; true — что-то изменилось.
type Edit func(root *hujson.Object) bool

// Apply применяет правки к тексту настроек. Пустой текст считается {}.
func Apply(data []byte, edits ...Edit) (out []byte, changed bool, err error) {
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}\n")
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	v, err := hujson.Parse(data)
	if err != nil {
		return nil, false, err
	}
	root, ok := v.Value.(*hujson.Object)
	if !ok {
		return nil, false, errors.New("в файле не объект JSON")
	}
	for _, e := range edits {
		if e(root) {
			changed = true
		}
	}
	if !changed {
		return data, false, nil
	}
	v.UpdateOffsets()
	out = v.Pack()
	if _, err := hujson.Standardize(append([]byte(nil), out...)); err != nil {
		return nil, false, fmt.Errorf("после правки файл не разбирается: %w", err)
	}
	return out, true, nil
}

// ApplyFile правит файл на диске: при изменении — резервная копия рядом и
// атомарная запись. Неразборчивый файл не меняется (UnparsableError).
func ApplyFile(path, manual string, edits ...Edit) (changed bool, bak string, err error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, "", err
	}
	out, changed, err := Apply(data, edits...)
	if err != nil {
		return false, "", &UnparsableError{Path: path, Err: err, Manual: manual}
	}
	if !changed {
		return false, "", nil
	}
	if len(data) > 0 {
		bak = fmt.Sprintf("%s.claudebox-%s.bak", path, time.Now().Format("20060102-150405"))
		if err := os.WriteFile(bak, data, 0o600); err != nil {
			return false, "", err
		}
	}
	if err := os.MkdirAll(dirOf(path), 0o755); err != nil {
		return false, bak, err
	}
	tmp := path + ".claudebox-tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return false, bak, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return false, bak, err
	}
	return true, bak, nil
}

func dirOf(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i < 0 {
		return "."
	}
	return p[:i]
}

// UserEdits — правки пользовательских настроек VS Code на компьютере:
// платформа linux для хоста claudebox и расширение Claude Code в списке
// расширений, которые ставятся на удалённую машину.
func UserEdits() []Edit {
	return []Edit{
		SetIn("remote.SSH.remotePlatform", HostAlias, `"linux"`),
		AddToArray("remote.SSH.defaultExtensions", ClaudeCode),
	}
}

// UserManual — что дописать руками, если файл настроек не разбирается.
const UserManual = `"remote.SSH.remotePlatform": { "claudebox": "linux" },
"remote.SSH.defaultExtensions": [ "anthropic.claude-code" ]`

// MachineEdits — правки настроек машины на сервере: профиль терминала
// «Claude — долгая задача», который подключает к сессии проекта.
func MachineEdits(sessionPath string) []Edit {
	prof, _ := json.Marshal(map[string]any{"path": sessionPath, "icon": "robot", "overrideName": true})
	return []Edit{SetIn("terminal.integrated.profiles.linux", SessionProfile, string(prof))}
}

// SetIn ставит root[obj][key] = valueJSON, создавая объект obj при нужде.
func SetIn(obj, key, valueJSON string) Edit {
	return func(root *hujson.Object) bool {
		child, changed := ensureObject(root, obj)
		return setMember(child, key, valueJSON, indentFor(child, indentFor(root, ""))) || changed
	}
}

// AddToArray дописывает строку в массив root[arr], если её там нет.
func AddToArray(arr, item string) Edit {
	return func(root *hujson.Object) bool {
		m := member(root, arr)
		if m == nil {
			b, _ := json.Marshal([]string{item})
			return setMember(root, arr, string(b), indentFor(root, ""))
		}
		a, ok := m.Value.Value.(*hujson.Array)
		if !ok {
			b, _ := json.Marshal([]string{item})
			m.Value.Value = mustParse(string(b)).Value
			return true
		}
		for _, e := range a.Elements {
			if lit, ok := e.Value.(hujson.Literal); ok && lit.Kind() == '"' && strings.EqualFold(lit.String(), item) {
				return false
			}
		}
		el := hujson.Value{Value: hujson.String(item)}
		if len(a.Elements) > 0 {
			el.BeforeExtra = hujson.Extra(lineIndent(a.Elements[0].BeforeExtra, " "))
		}
		a.Elements = append(a.Elements, el)
		return true
	}
}

func member(obj *hujson.Object, name string) *hujson.ObjectMember {
	for i := range obj.Members {
		if lit, ok := obj.Members[i].Name.Value.(hujson.Literal); ok && lit.String() == name {
			return &obj.Members[i]
		}
	}
	return nil
}

func ensureObject(root *hujson.Object, name string) (*hujson.Object, bool) {
	if m := member(root, name); m != nil {
		if o, ok := m.Value.Value.(*hujson.Object); ok {
			return o, false
		}
		m.Value.Value = &hujson.Object{}
		return m.Value.Value.(*hujson.Object), true
	}
	setMember(root, name, "{}", indentFor(root, ""))
	return member(root, name).Value.Value.(*hujson.Object), true
}

// setMember ставит obj[name] = valueJSON; false — значение уже такое.
func setMember(obj *hujson.Object, name, valueJSON, indent string) bool {
	nv := mustParse(valueJSON)
	if m := member(obj, name); m != nil {
		if sameJSON(m.Value, nv) {
			return false
		}
		m.Value.Value = nv.Value
		return true
	}
	outer := ""
	if i := strings.LastIndex(indent, "\t"); i >= 0 {
		outer = indent[:i]
	} else if len(indent) >= 2 {
		outer = indent[:len(indent)-2]
	}
	obj.Members = append(obj.Members, hujson.ObjectMember{
		Name:  hujson.Value{BeforeExtra: hujson.Extra("\n" + indent), Value: hujson.String(name)},
		Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: nv.Value},
	})
	if !bytes.Contains(obj.AfterExtra, []byte("\n")) {
		obj.AfterExtra = hujson.Extra("\n" + outer)
	}
	return true
}

func mustParse(s string) hujson.Value {
	v, err := hujson.Parse([]byte(s))
	if err != nil {
		panic(err)
	}
	return v
}

func sameJSON(a, b hujson.Value) bool {
	x, err1 := hujson.Standardize(a.Clone().Pack())
	y, err2 := hujson.Standardize(b.Clone().Pack())
	if err1 != nil || err2 != nil {
		return false
	}
	var cx, cy any
	if json.Unmarshal(x, &cx) != nil || json.Unmarshal(y, &cy) != nil {
		return false
	}
	bx, _ := json.Marshal(cx)
	by, _ := json.Marshal(cy)
	return bytes.Equal(bx, by)
}

// indentFor — отступ членов объекта: как у первого члена, иначе внешний + таб.
func indentFor(obj *hujson.Object, outer string) string {
	if len(obj.Members) > 0 {
		if ind := lineIndent(obj.Members[0].Name.BeforeExtra, ""); strings.HasPrefix(ind, "\n") {
			return strings.TrimPrefix(ind, "\n")
		}
	}
	return outer + "\t"
}

// lineIndent — пробелы последней строки в extra вместе с переводом строки.
func lineIndent(extra hujson.Extra, def string) string {
	s := string(extra)
	i := strings.LastIndex(s, "\n")
	if i < 0 {
		return def
	}
	ws := s[i+1:]
	if strings.TrimLeft(ws, " \t") != "" {
		return def
	}
	return "\n" + ws
}
