package ops

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"claudebox/internal/config"
	"claudebox/internal/server"
)

// fakeDesktop — рабочий стол для тестов: запоминает вызовы.
type fakeDesktop struct {
	mu        sync.Mutex
	settings  string
	codeCalls [][]string
	opened    []string
	terminals []string
	git       string
	noSSH     bool
}

func (f *fakeDesktop) FindCode() (string, bool) { return "code", true }
func (f *fakeDesktop) InstallCode(context.Context, func(int64, int64)) (string, error) {
	return "code", nil
}
func (f *fakeDesktop) CodeSettingsPath() string { return f.settings }
func (f *fakeDesktop) RunCode(_ context.Context, _ string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.codeCalls = append(f.codeCalls, args)
	if len(args) > 0 && args[0] == "--list-extensions" {
		return "ms-vscode-remote.remote-ssh\n", nil
	}
	return "", nil
}
func (f *fakeDesktop) PickFolder(string) (string, error) { return "", nil }
func (f *fakeDesktop) OpenURL(u string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, u)
	return nil
}
func (f *fakeDesktop) OpenTerminal(title, cmd string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminals = append(f.terminals, title+"|"+cmd)
	return nil
}
func (f *fakeDesktop) SSHClient() (string, bool) { return "/usr/bin/true", !f.noSSH }
func (f *fakeDesktop) Git() (string, bool)       { return f.git, f.git != "" }
func (f *fakeDesktop) Name() string               { return "test" }

// testEnv — компьютер и «сервер» во временных папках.
type testEnv struct {
	ops      *Ops
	srv      *server.Local
	desk     *fakeDesktop
	computer string // домашняя папка «компьютера»
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	root := t.TempDir()
	srv, err := server.NewLocal(filepath.Join(root, "server"))
	if err != nil {
		t.Fatal(err)
	}
	comp := filepath.Join(root, "computer")
	for _, d := range []string{".ssh", ".claude", "config"} {
		if err := os.MkdirAll(filepath.Join(comp, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	git, _ := exec.LookPath("git")
	desk := &fakeDesktop{settings: filepath.Join(comp, "Code", "User", "settings.json"), git: git}
	o := New(Env{
		SSHDir:    filepath.Join(comp, ".ssh"),
		ClaudeDir: filepath.Join(comp, ".claude"),
		Store:     config.Store{Dir: filepath.Join(comp, "config")},
		Desktop:   desk,
		Hostname:  "test-pc",
	})
	o.Connect = func(context.Context) (server.Server, error) { return srv, nil }
	if err := o.Store.Save(config.Config{Addr: "203.0.113.10:22"}); err != nil {
		t.Fatal(err)
	}
	return &testEnv{ops: o, srv: srv, desk: desk, computer: comp}
}

// write кладёт файл (с папками).
func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// fakeBin кладёт в PATH «сервера» подменённую команду.
func fakeBin(t *testing.T, srv *server.Local, name, script string) {
	t.Helper()
	p := filepath.Join(srv.Bin, name)
	if err := os.WriteFile(p, []byte("#!/bin/bash\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// gitRun — git на компьютере в папке dir.
func gitRun(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// breakingServer — сервер, у которого поток на вход обрывается после limit байт
// (как при обрыве связи).
type breakingServer struct {
	server.Server
	limit int64
}

func (b *breakingServer) Run(ctx context.Context, cmd string, stdin io.Reader, stdout, stderr io.Writer) error {
	if stdin != nil {
		stdin = &breakingReader{r: stdin, left: b.limit}
	}
	return b.Server.Run(ctx, cmd, stdin, stdout, stderr)
}

func (b *breakingServer) Dial(ctx context.Context, addr string) (net.Conn, error) {
	return b.Server.Dial(ctx, addr)
}

type breakingReader struct {
	r    io.Reader
	left int64
}

func (b *breakingReader) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	return n, err
}
