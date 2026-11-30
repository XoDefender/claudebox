// Package sshkeys — ключ claudebox и свои записи в папке SSH пользователя:
// блок Host claudebox в ~/.ssh/config и отпечаток сервера в known_hosts.
// Чужие ключи и записи не трогаются, перед изменением файла делается
// резервная копия.
package sshkeys

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Alias — имя сервера в ~/.ssh/config и known_hosts.
const Alias = "claudebox"

// KeyName — имя файла ключа claudebox в папке SSH.
const KeyName = "claudebox_ed25519"

// Key — ключ claudebox.
type Key struct {
	Path   string
	Signer ssh.Signer
	// Public — строка открытого ключа (формат authorized_keys) с комментарием.
	Public string
}

// EnsureKey находит ключ claudebox в sshDir или создаёт его. Другие файлы
// папки не трогаются. created — ключ создан сейчас.
func EnsureKey(sshDir, comment string) (k Key, created bool, err error) {
	path := filepath.Join(sshDir, KeyName)
	if b, err := os.ReadFile(path); err == nil {
		signer, err := ssh.ParsePrivateKey(b)
		if err != nil {
			return Key{}, false, fmt.Errorf("ключ %s не читается: %w", path, err)
		}
		pub := publicLine(signer.PublicKey(), comment)
		if pb, err := os.ReadFile(path + ".pub"); err == nil {
			if pk, c, _, _, err := ssh.ParseAuthorizedKey(pb); err == nil && bytes.Equal(pk.Marshal(), signer.PublicKey().Marshal()) {
				pub = publicLine(pk, c)
			}
		} else {
			_ = os.WriteFile(path+".pub", []byte(pub+"\n"), 0o644)
		}
		_ = restrictToOwner(path)
		return Key{Path: path, Signer: signer, Public: pub}, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Key{}, false, err
	}

	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return Key{}, false, err
	}
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Key{}, false, err
	}
	block, err := ssh.MarshalPrivateKey(privKey, comment)
	if err != nil {
		return Key{}, false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, pem.EncodeToMemory(block), 0o600); err != nil {
		return Key{}, false, err
	}
	if err := restrictToOwner(tmp); err != nil {
		os.Remove(tmp)
		return Key{}, false, fmt.Errorf("не удалось закрыть ключ от других пользователей: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return Key{}, false, err
	}
	sshPub, err := ssh.NewPublicKey(pubKey)
	if err != nil {
		return Key{}, false, err
	}
	pub := publicLine(sshPub, comment)
	if err := os.WriteFile(path+".pub", []byte(pub+"\n"), 0o644); err != nil {
		return Key{}, false, err
	}
	signer, err := ssh.NewSignerFromKey(privKey)
	if err != nil {
		return Key{}, false, err
	}
	return Key{Path: path, Signer: signer, Public: pub}, true, nil
}

func publicLine(k ssh.PublicKey, comment string) string {
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
	if comment != "" {
		line += " " + comment
	}
	return line
}

var commentUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// Comment — короткий комментарий ключа: claudebox-<имя компьютера>.
// Строка ключа должна быть короткой: её вставляют в веб-консоль провайдера.
func Comment(hostname string) string {
	h := strings.SplitN(hostname, ".", 2)[0]
	h = strings.Trim(commentUnsafe.ReplaceAllString(h, "-"), "-")
	if len(h) > 20 {
		h = h[:20]
	}
	if h == "" {
		return "claudebox"
	}
	return "claudebox-" + strings.ToLower(h)
}

// backup копирует файл рядом с отметкой времени. Нечего копировать — не ошибка.
func backup(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	bak := fmt.Sprintf("%s.claudebox-%s.bak", path, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(bak, b, 0o600); err != nil {
		return "", err
	}
	return bak, nil
}

// writeIfChanged пишет файл атомарно, если содержимое меняется, и перед этим
// делает резервную копию прежнего. Возвращает путь копии ("" — копии нет).
func writeIfChanged(path string, data []byte, perm os.FileMode) (changed bool, bak string, err error) {
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, data) {
		return false, "", nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, "", err
	}
	if bak, err = backup(path); err != nil {
		return false, "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, bak, err
	}
	tmp := path + ".claudebox-tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return false, bak, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return false, bak, err
	}
	return true, bak, nil
}
