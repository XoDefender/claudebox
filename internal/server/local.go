package server

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Local — «сервер» во временной папке: команды выполняет локальный bash,
// домашняя папка — Home, а Bin стоит первым в PATH (туда тесты кладут
// подменённые curl, claude, docker и вспомогательные команды).
type Local struct {
	Home string
	Bin  string
	Env  []string // дополнительные переменные окружения
}

// NewLocal создаёт «сервер» в папке dir.
func NewLocal(dir string) (*Local, error) {
	l := &Local{Home: filepath.Join(dir, "home"), Bin: filepath.Join(dir, "bin")}
	for _, d := range []string{l.Home, l.Bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// User — «сервер» работает от имени dev.
func (l *Local) User() string { return "dev" }

// Run выполняет команду в локальном bash.
func (l *Local) Run(ctx context.Context, cmd string, stdin io.Reader, stdout, stderr io.Writer) error {
	c := exec.CommandContext(ctx, "bash", "-c", cmd)
	c.Dir = l.Home
	env := []string{}
	for _, kv := range os.Environ() {
		k := kv[:strings.IndexByte(kv+"=", '=')]
		switch k {
		case "HOME", "PATH", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_DIR", "GIT_WORK_TREE", "XDG_CONFIG_HOME", "CLAUDE_CONFIG_DIR":
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+l.Home, "PATH="+l.Bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C")
	env = append(env, l.Env...)
	c.Env = env
	c.Stdin = stdin
	var errTail tailBuffer
	c.Stdout = orDiscard(stdout)
	c.Stderr = io.MultiWriter(orDiscard(stderr), &errTail)
	err := c.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code := ee.ExitCode()
		if code < 0 {
			code = 255
		}
		return &ExitError{Code: code, Stderr: errTail.String()}
	}
	return err
}

// Dial соединяется с локальным адресом.
func (l *Local) Dial(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

// Close ничего не делает.
func (l *Local) Close() error { return nil }
