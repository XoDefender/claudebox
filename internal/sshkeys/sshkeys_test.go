package sshkeys

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// К2: ключ claudebox создаётся один раз, ключи ученика не меняются.
func TestEnsureKeyKeepsUserKeys(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".ssh")
	os.MkdirAll(dir, 0o700)
	mine := map[string]string{"id_ed25519": "PRIVATE-MINE", "id_ed25519.pub": "ssh-ed25519 AAAA mine", "id_rsa": "RSA-MINE"}
	for n, b := range mine {
		os.WriteFile(filepath.Join(dir, n), []byte(b), 0o600)
	}
	k, created, err := EnsureKey(dir, "claudebox-pc")
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if !strings.HasPrefix(k.Public, "ssh-ed25519 ") || !strings.HasSuffix(k.Public, " claudebox-pc") {
		t.Fatalf("открытый ключ %q", k.Public)
	}
	info, _ := os.Stat(k.Path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("права ключа %v", info.Mode().Perm())
	}
	b, _ := os.ReadFile(k.Path)
	if !strings.Contains(string(b), "OPENSSH PRIVATE KEY") {
		t.Error("ключ не в формате OpenSSH")
	}
	k2, created, err := EnsureKey(dir, "other")
	if err != nil || created || k2.Public != k.Public {
		t.Fatalf("повторно: created=%v err=%v %q", created, err, k2.Public)
	}
	for n, want := range mine {
		got, _ := os.ReadFile(filepath.Join(dir, n))
		if string(got) != want {
			t.Errorf("ключ ученика %s изменён", n)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != len(mine)+2 {
		t.Errorf("в папке SSH лишние файлы: %d", len(entries))
	}
}

const userConfig = `AddKeysToAgent yes

Host github.com
    IdentityFile ~/.ssh/id_ed25519

Host *
    ServerAliveInterval 60
`

// К19: свой блок заменяется, чужие записи целы, резервная копия есть.
func TestWriteSSHConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	os.WriteFile(path, []byte(userConfig), 0o600)
	e := HostEntry{Addr: "203.0.113.10:22", KeyPath: filepath.Join(dir, KeyName), SSHDir: dir}
	bak, err := WriteSSHConfig(e)
	if err != nil {
		t.Fatal(err)
	}
	if bak == "" {
		t.Fatal("нет резервной копии")
	}
	if b, _ := os.ReadFile(bak); string(b) != userConfig {
		t.Fatal("резервная копия не та")
	}
	got, _ := os.ReadFile(path)
	s := string(got)
	if !strings.HasPrefix(s, beginMark) || !strings.HasSuffix(s, userConfig) {
		t.Fatalf("config:\n%s", s)
	}
	for _, want := range []string{"Host claudebox\n", "HostName 203.0.113.10", "User dev", "IdentityFile " + filepath.ToSlash(e.KeyPath), "HostKeyAlias claudebox", "ServerAliveInterval 30", "Host *\n" + endMark} {
		if !strings.Contains(s, want) {
			t.Errorf("нет %q", want)
		}
	}
	// Повторно с тем же адресом — без изменений и новых копий.
	if bak, err := WriteSSHConfig(e); err != nil || bak != "" {
		t.Fatalf("повтор: bak=%q err=%v", bak, err)
	}
	// Другой адрес — блок заменяется, а не дублируется.
	e.Addr = "198.51.100.7:2222"
	if _, err := WriteSSHConfig(e); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	s = string(got)
	if strings.Count(s, "Host claudebox") != 1 || !strings.Contains(s, "HostName 198.51.100.7") || !strings.Contains(s, "Port 2222") || strings.Contains(s, "203.0.113.10") {
		t.Fatalf("после смены адреса:\n%s", s)
	}
	if !strings.HasSuffix(s, userConfig) {
		t.Fatal("чужие записи изменены")
	}
}

func TestWriteSSHConfigNewFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".ssh")
	bak, err := WriteSSHConfig(HostEntry{Addr: "1.2.3.4:22", KeyPath: filepath.Join(dir, KeyName), SSHDir: dir})
	if err != nil || bak != "" {
		t.Fatalf("bak=%q err=%v", bak, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config")); err != nil {
		t.Fatal(err)
	}
}

func TestWriteKnownHosts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known_hosts")
	other := "github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"
	os.WriteFile(path, []byte(other+"claudebox ssh-ed25519 AAAAold\n"), 0o644)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k, _ := ssh.NewPublicKey(pub)
	if _, err := WriteKnownHosts(dir, []ssh.PublicKey{k}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	s := string(got)
	if !strings.HasPrefix(s, other) || strings.Contains(s, "AAAAold") || strings.Count(s, "claudebox ") != 1 {
		t.Fatalf("known_hosts:\n%s", s)
	}
	if bak, err := WriteKnownHosts(dir, []ssh.PublicKey{k}); err != nil || bak != "" {
		t.Fatalf("повтор: %q %v", bak, err)
	}
}

func TestParsePublicKey(t *testing.T) {
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl laptop"
	if n, _, err := ParsePublicKey("\ufeff " + key + "\r"); err != nil || n != key {
		t.Fatalf("%q %v", n, err)
	}
	if n, _, err := ParsePublicKey("echo '" + key + "' >> /home/dev/.ssh/authorized_keys"); err != nil || n != key {
		t.Fatalf("команда консоли: %q %v", n, err)
	}
	for _, cmd := range []string{
		"claudebox add-computer '" + key + "'",
		"~/.local/bin/claudebox add-computer '" + key + "'",
		"& 'C:\\Users\\a\\claudebox.exe' add-computer \"" + key + "\"",
		"claudebox add-computer " + key,
	} {
		if n, _, err := ParsePublicKey(cmd); err != nil || n != key {
			t.Fatalf("команда add-computer %q: %q %v", cmd, n, err)
		}
	}
	if _, _, err := ParsePublicKey("-----BEGIN OPENSSH PRIVATE KEY-----"); err == nil || !strings.Contains(err.Error(), "закрытый") {
		t.Fatalf("закрытый ключ: %v", err)
	}
}

func TestComment(t *testing.T) {
	if c := Comment("Ivans-MacBook-Pro.local"); c != "claudebox-ivans-macbook-pro" {
		t.Fatal(c)
	}
	if c := Comment("ДОМАШНИЙ-ПК"); c != "claudebox" {
		t.Fatal(c)
	}
}
