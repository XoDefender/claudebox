package ops

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// withHintEnv подменяет окружение подсказок: программа лежит в self, окно
// находит по имени claudebox файл inPath ("" — не находит).
func withHintEnv(t *testing.T, osName, home, self, inPath string) {
	t.Helper()
	oldSelf, oldLook, oldHome, oldOS := selfPath, lookPath, homeDir, hostOS
	t.Cleanup(func() { selfPath, lookPath, homeDir, hostOS = oldSelf, oldLook, oldHome, oldOS })
	selfPath = func() (string, error) { return self, nil }
	lookPath = func(string) (string, error) {
		if inPath == "" {
			return "", errors.New("not found")
		}
		return inPath, nil
	}
	homeDir = func() (string, error) { return home, nil }
	hostOS = osName
}

// К42: подсказка работает в том же окне — короткая, когда окно находит эту
// программу по имени, и с полным путём, когда нет.
func TestCmdHint(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	self := filepath.Join(home, ".local", "bin", "claudebox")
	other := filepath.Join(dir, "other", "claudebox")
	for _, f := range []string{self, other} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "link-claudebox")
	if err := os.Symlink(self, link); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name, os, self, inPath, want string
	}{
		{"окно находит эту программу", "darwin", self, self, "claudebox start"},
		{"окно находит её через ссылку", "darwin", self, link, "claudebox start"},
		{"окно не знает команду (сразу после установки)", "darwin", self, "", "~/.local/bin/claudebox start"},
		{"в PATH окна другая claudebox", "darwin", self, other, "~/.local/bin/claudebox start"},
		{"программа вне домашней папки", "darwin", other, "", other + " start"},
		{"Windows, окно не знает команду", "windows", `C:\Users\Анна\AppData\Local\Programs\claudebox\claudebox.exe`, "", `& 'C:\Users\Анна\AppData\Local\Programs\claudebox\claudebox.exe' start`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withHintEnv(t, c.os, home, c.self, c.inPath)
			if got := Cmd("start"); got != c.want {
				t.Fatalf("Cmd = %q, ждали %q", got, c.want)
			}
		})
	}

	withHintEnv(t, "darwin", home, filepath.Join(dir, "my apps", "claudebox"), "")
	if got := Cmd("login"); got != "'"+filepath.Join(dir, "my apps", "claudebox")+"' login" {
		t.Fatalf("путь с пробелом не в кавычках: %q", got)
	}
}
