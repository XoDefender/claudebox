package sshkeys

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	beginMark = "# >>> claudebox: этот блок пишет claudebox, правки в нём будут заменены >>>"
	endMark   = "# <<< claudebox <<<"
)

// HostEntry — что записать в блок Host claudebox.
type HostEntry struct {
	Addr    string // хост:порт
	KeyPath string // путь к закрытому ключу
	SSHDir  string // папка SSH (для записи пути ключа через ~)
}

// Block — текст блока для ~/.ssh/config.
func Block(e HostEntry) string {
	host, port, err := net.SplitHostPort(e.Addr)
	if err != nil {
		host, port = e.Addr, "22"
	}
	key := filepath.ToSlash(e.KeyPath)
	if home, err := os.UserHomeDir(); err == nil {
		if def := filepath.Join(home, ".ssh"); filepath.Clean(e.SSHDir) == filepath.Clean(def) {
			key = "~/.ssh/" + filepath.Base(e.KeyPath)
		}
	}
	if strings.ContainsAny(key, " \t") {
		key = `"` + key + `"`
	}
	var b strings.Builder
	b.WriteString(beginMark + "\n")
	b.WriteString("Host " + Alias + "\n")
	b.WriteString("    HostName " + host + "\n")
	b.WriteString("    Port " + port + "\n")
	b.WriteString("    User dev\n")
	b.WriteString("    IdentityFile " + key + "\n")
	b.WriteString("    IdentitiesOnly yes\n")
	b.WriteString("    HostKeyAlias " + Alias + "\n")
	b.WriteString("    StrictHostKeyChecking yes\n")
	b.WriteString("    ServerAliveInterval 30\n")
	b.WriteString("    ServerAliveCountMax 4\n")
	// Блок стоит в начале файла: первая подходящая настройка в ssh_config
	// выигрывает. «Host *» после него возвращает остальной файл в прежнюю
	// область действия — для всех хостов, как было.
	b.WriteString("Host *\n")
	b.WriteString(endMark + "\n")
	return b.String()
}

// WriteSSHConfig ставит блок claudebox в начало ~/.ssh/config, заменяя прежний
// блок claudebox. Остальное содержимое не меняется. Перед изменением —
// резервная копия. Возвращает путь копии ("" — файл не менялся или его не было).
func WriteSSHConfig(e HostEntry) (bak string, err error) {
	path := filepath.Join(e.SSHDir, "config")
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	rest := stripBlock(old)
	rest = bytes.TrimPrefix(rest, []byte("\xef\xbb\xbf"))
	rest = bytes.TrimLeft(rest, "\r\n")
	out := []byte(Block(e))
	if len(rest) > 0 {
		out = append(out, '\n')
		out = append(out, rest...)
		if !bytes.HasSuffix(out, []byte("\n")) {
			out = append(out, '\n')
		}
	}
	if err := os.MkdirAll(e.SSHDir, 0o700); err != nil {
		return "", err
	}
	_, bak, err = writeIfChanged(path, out, 0o600)
	return bak, err
}

// stripBlock убирает из файла блок claudebox (между отметками).
func stripBlock(b []byte) []byte {
	s := string(b)
	for {
		i := strings.Index(s, beginMark)
		if i < 0 {
			break
		}
		j := strings.Index(s[i:], endMark)
		if j < 0 {
			break
		}
		end := i + j + len(endMark)
		for end < len(s) && (s[end] == '\r' || s[end] == '\n') {
			end++
		}
		s = s[:i] + s[end:]
	}
	return []byte(s)
}

// WriteKnownHosts записывает ключи сервера в known_hosts под именем claudebox,
// заменяя прежние записи claudebox. Чужие записи не трогаются.
func WriteKnownHosts(sshDir string, keys []ssh.PublicKey) (bak string, err error) {
	if len(keys) == 0 {
		return "", errors.New("нет ключей сервера для known_hosts")
	}
	path := filepath.Join(sshDir, "known_hosts")
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var out []string
	for _, line := range strings.Split(string(old), "\n") {
		trimmed := strings.TrimRight(line, "\r")
		if isOurKnownHost(trimmed) {
			continue
		}
		out = append(out, trimmed)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	for _, k := range keys {
		out = append(out, Alias+" "+strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))))
	}
	data := []byte(strings.Join(out, "\n") + "\n")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return "", err
	}
	_, bak, err = writeIfChanged(path, data, 0o644)
	return bak, err
}

func isOurKnownHost(line string) bool {
	f := strings.Fields(line)
	if len(f) < 2 {
		return false
	}
	hosts := f[0]
	if strings.HasPrefix(hosts, "@") && len(f) >= 3 { // @cert-authority / @revoked
		hosts = f[1]
	}
	for _, h := range strings.Split(hosts, ",") {
		if h == Alias {
			return true
		}
	}
	return false
}

// ParseHostKeys разбирает строки открытых ключей сервера (формат *.pub).
func ParseHostKeys(text string) []ssh.PublicKey {
	var keys []ssh.PublicKey
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			continue
		}
		id := string(k.Marshal())
		if seen[id] {
			continue
		}
		seen[id] = true
		keys = append(keys, k)
	}
	return keys
}

// FormatKey — ключ в одну строку (формат authorized_keys без комментария).
func FormatKey(k ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
}

// ParseKey — обратное FormatKey.
func ParseKey(s string) (ssh.PublicKey, error) {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(s))
	if err != nil {
		return nil, fmt.Errorf("запомненный ключ сервера не читается: %w", err)
	}
	return k, nil
}
