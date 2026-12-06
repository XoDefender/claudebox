package ops

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Подсказки команд: ученик копирует команду из подсказки и вставляет её в то
// же окно терминала. Сразу после установки на macOS это окно ещё не знает
// команду claudebox (PATH обновится только в новых окнах), и короткая
// подсказка дала бы «command not found» — тогда в ней полный путь к программе.

// Подмена в тестах.
var (
	selfPath = os.Executable
	lookPath = exec.LookPath
	homeDir  = os.UserHomeDir
	hostOS   = runtime.GOOS
)

// Cmd — команда claudebox с аргументами в том виде, который работает в окне
// терминала, где её покажут: «claudebox login» или «~/.local/bin/claudebox login».
func Cmd(args string) string {
	p := cmdPrefix()
	if args == "" {
		return p
	}
	return p + " " + args
}

// cmdPrefix — как вызвать эту программу из окна, откуда она запущена: окно
// находит её по имени, только если в его PATH лежит этот же файл.
func cmdPrefix() string {
	self, err := selfPath()
	if err != nil {
		return "claudebox"
	}
	if found, err := lookPath("claudebox"); err == nil && sameFile(found, self) {
		return "claudebox"
	}
	return fullPrefix(self)
}

func sameFile(a, b string) bool {
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		if rb, err := filepath.EvalSymlinks(b); err == nil && ra == rb {
			return true
		}
	}
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

// fullPrefix — вызов программы по полному пути: в PowerShell через «&», в
// оболочке macOS — путь от домашней папки, если он без особых символов.
func fullPrefix(self string) string {
	if hostOS == "windows" {
		return "& '" + strings.ReplaceAll(self, "'", "''") + "'"
	}
	if home, err := homeDir(); err == nil && home != "" {
		if rest, ok := strings.CutPrefix(self, strings.TrimSuffix(home, "/")+"/"); ok && shellSafe(rest) {
			return "~/" + rest
		}
	}
	return shellArg(self)
}

// shellArg — аргумент для оболочки macOS: как есть или в одинарных кавычках.
func shellArg(s string) string {
	if shellSafe(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellSafe — путь можно вставить в оболочку без кавычек.
func shellSafe(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("/._-+@%", r):
		default:
			return false
		}
	}
	return true
}
