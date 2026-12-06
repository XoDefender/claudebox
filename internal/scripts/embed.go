// Package scripts — скрипты bash, которые claudebox выполняет на сервере.
package scripts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// ServerSetup — настройка сервера от root.
//
//go:embed server-setup.sh
var ServerSetup string

// SSHKeepalive — закрытие брошенных соединений в sshd.
//
//go:embed sshd-keepalive.sh
var SSHKeepalive string

// ReceiveProject — приём проекта (поток tar на входе).
//
//go:embed receive-project.sh
var ReceiveProject string

// ReceiveClaude — приём настройки Claude (поток tar на входе).
//
//go:embed receive-claude.sh
var ReceiveClaude string

// Facts — факты о сервере для строки над меню и «Проверить».
//
//go:embed facts.sh
var Facts string

// Session — вспомогательная команда долгой задачи (~/.claudebox/bin).
//
//go:embed claudebox-session
var Session string

// Browser — вспомогательная команда браузера на сервере (~/.claudebox/bin).
//
//go:embed claudebox-browser
var Browser string

// HelpersSum — отпечаток вспомогательных команд: по нему видно, что на
// сервере они той же версии, что в программе.
func HelpersSum() string {
	h := sha256.New()
	h.Write([]byte(Session))
	h.Write([]byte{0})
	h.Write([]byte(Browser))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// RunDetached — запуск скрипта настройки отдельно от сеанса SSH.
//
//go:embed run-detached.sh
var RunDetached string
