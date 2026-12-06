package sshkeys

import (
	"errors"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"
)

var allowedTypes = map[string]bool{
	ssh.KeyAlgoED25519:    true,
	ssh.KeyAlgoRSA:        true,
	ssh.KeyAlgoECDSA256:   true,
	ssh.KeyAlgoECDSA384:   true,
	ssh.KeyAlgoECDSA521:   true,
	ssh.KeyAlgoSKED25519:  true,
	ssh.KeyAlgoSKECDSA256: true,
}

// ErrNotPublicKey — строка не открытый ключ SSH.
var ErrNotPublicKey = errors.New("это не открытый ключ SSH")

var (
	consoleCmd     = regexp.MustCompile(`^echo\s+'([^']+)'\s*>>`)
	addComputerCmd = regexp.MustCompile(`(?:^|\s)add-computer\s+(.+)$`)
)

// ParsePublicKey проверяет, что строка — ровно один открытый ключ SSH
// (ed25519, rsa или ecdsa), и возвращает его в виде «тип ключ [комментарий]».
// Принимаются и команды, которые показывает claudebox: для веб-консоли
// (echo '<ключ>' >> …) и для подключённого компьютера (claudebox add-computer
// '<ключ>'), — их вставляют целиком. Закрытые ключи, ключи с параметрами (command=…) и
// всё прочее отвергаются.
func ParsePublicKey(line string) (normalized string, key ssh.PublicKey, err error) {
	s := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
	if m := consoleCmd.FindStringSubmatch(s); m != nil {
		s = strings.TrimSpace(m[1])
	} else if m := addComputerCmd.FindStringSubmatch(s); m != nil {
		s = strings.Trim(strings.TrimSpace(m[1]), `'"`)
	}
	if strings.Contains(s, "PRIVATE KEY") {
		return "", nil, errors.New("это закрытый ключ — его нельзя никому передавать; нужна строка открытого ключа, которая начинается с ssh-ed25519")
	}
	if strings.ContainsAny(s, "\r\n") {
		return "", nil, errors.New("нужна одна строка открытого ключа")
	}
	f := strings.Fields(s)
	if len(f) < 2 || !allowedTypes[f[0]] {
		return "", nil, ErrNotPublicKey
	}
	k, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(s))
	if err != nil || len(opts) > 0 || len(rest) > 0 || k.Type() != f[0] {
		return "", nil, ErrNotPublicKey
	}
	out := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
	if comment = strings.TrimSpace(comment); comment != "" {
		out += " " + comment
	}
	return out, k, nil
}
