// Package config — свои данные claudebox на компьютере: адрес сервера,
// отпечаток его ключа, путь к ключу. К одному компьютеру подключён один сервер.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Config — что claudebox помнит о сервере.
type Config struct {
	// Addr — хост:порт сервера.
	Addr string `json:"addr"`
	// HostKey — открытый ключ сервера, запомненный при первом входе
	// (формат authorized_keys).
	HostKey string `json:"host_key,omitempty"`
	// KeyPath — путь к закрытому ключу claudebox.
	KeyPath string `json:"key_path,omitempty"`
	// Primary — этот компьютер настраивал сервер по паролю root (первый
	// компьютер). Второй компьютер настройку Claude сам не переносит.
	Primary bool `json:"primary,omitempty"`
	// ClaudeSynced — настройка Claude уже перенесена при первой настройке:
	// повторная настройка её не трогает, чтобы не затереть более новую на
	// сервере (заново — из меню).
	ClaudeSynced bool `json:"claude_synced,omitempty"`
	// Home — домашняя папка dev на сервере.
	Home string `json:"home,omitempty"`
	// SetupDone — настройка хоть раз дошла до конца.
	SetupDone bool `json:"setup_done,omitempty"`
	// ClaudeAccount — аккаунт Claude есть: ученик хоть раз дошёл до страницы
	// чата claude.ai в браузере сервера (или Claude Code на сервере вошёл).
	ClaudeAccount bool `json:"claude_account,omitempty"`
	// ClaudeMissing — чем кончились последние этапы claudebox start (или
	// установки) и проверочный вопрос: чего не хватало, чтобы Claude
	// заработал; "" — Claude ответил. Только для строки над меню: этапы
	// claudebox start выясняются заново.
	ClaudeMissing string `json:"claude_missing,omitempty"`
}

// Store читает и пишет config.json в папке Dir.
type Store struct {
	Dir string
}

// DefaultStore — папка настроек пользователя: ~/Library/Application Support/claudebox
// на macOS, %AppData%\claudebox на Windows.
func DefaultStore() (Store, error) {
	if d := os.Getenv("CLAUDEBOX_CONFIG_DIR"); d != "" {
		return Store{Dir: d}, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return Store{}, err
	}
	return Store{Dir: filepath.Join(base, "claudebox")}, nil
}

func (s Store) path() string { return filepath.Join(s.Dir, "config.json") }

// LogPath — файл с техническими подробностями последней настройки.
func (s Store) LogPath(name string) string { return filepath.Join(s.Dir, name) }

// Load читает настройки; если их нет — пустые настройки без ошибки.
func (s Store) Load() (Config, error) {
	var c Config
	b, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Save пишет настройки атомарно.
func (s Store) Save(c Config) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path() + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path())
}
