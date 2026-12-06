package ops

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"claudebox/internal/config"
	"claudebox/internal/server"
	"claudebox/internal/sshkeys"

	"golang.org/x/crypto/ssh"
)

// recUI — UI установки, который запоминает сказанное.
type recUI struct {
	mu       sync.Mutex
	lines    []string
	password string
	asked    int
	confirm  bool
	shown    string
	// interruptAfter — через сколько «ученик нажмёт Ctrl+C» в прерываемом
	// участке; 0 — не нажмёт.
	interruptAfter time.Duration
}

func (u *recUI) add(s string)                       { u.mu.Lock(); u.lines = append(u.lines, s); u.mu.Unlock() }
func (u *recUI) Step(n, total int, title string)    { u.add("step " + title) }
func (u *recUI) Info(m string)                      { u.add("info " + m) }
func (u *recUI) Warn(m string)                      { u.add("warn " + m) }
func (u *recUI) Note(m string)                      { u.add("note " + m) }
func (u *recUI) Progress(string, int64, int64)      {}
func (u *recUI) AskPassword(string) (string, error) { u.asked++; return u.password, nil }
func (u *recUI) Confirm(q string) bool              { u.add("confirm " + q); return u.confirm }
func (u *recUI) ShowNewComputerKey(pub, cmd string) { u.shown = pub + "\n" + cmd }
func (u *recUI) Interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	if u.interruptAfter > 0 {
		return context.WithTimeout(ctx, u.interruptAfter)
	}
	return context.WithCancel(ctx)
}
func (u *recUI) text() string { u.mu.Lock(); defer u.mu.Unlock(); return strings.Join(u.lines, "\n") }

func hostKey(t *testing.T) ssh.PublicKey {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := ssh.NewPublicKey(pub)
	return k
}

// dialScript — подменённый вход: решает по пользователю и способу входа.
type dialScript struct {
	mu    sync.Mutex
	calls []string
	key   ssh.PublicKey
	fn    func(o server.DialOptions, n int) error
	prep  func(l *server.Local) // готовит «сервер» перед входом
}

func (d *dialScript) dial(ctx context.Context, o server.DialOptions) (server.Server, error) {
	d.mu.Lock()
	n := len(d.calls)
	how := "key"
	if o.Password != "" {
		how = "password"
	}
	d.calls = append(d.calls, o.User+"/"+how)
	d.mu.Unlock()
	if o.HostKey != nil && string(o.HostKey.Marshal()) != string(d.key.Marshal()) {
		return nil, &server.HostKeyChangedError{Want: ssh.FingerprintSHA256(o.HostKey), Got: ssh.FingerprintSHA256(d.key)}
	}
	if o.SeenHostKey != nil {
		o.SeenHostKey(d.key)
	}
	if err := d.fn(o, n); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "claudebox-test-")
	if err != nil {
		return nil, err
	}
	l, _ := server.NewLocal(dir)
	if d.prep != nil {
		d.prep(l)
	}
	return l, nil
}

func setupEnv(t *testing.T, d *dialScript) (*Ops, sshkeys.Key) {
	e := newTestEnv(t)
	e.ops.DialSSH = d.dial
	e.ops.Store.Save(config.Config{})
	key, _, err := sshkeys.EnsureKey(e.ops.SSHDir, "claudebox-test")
	if err != nil {
		t.Fatal(err)
	}
	return e.ops, key
}

var authFail = func(passwordOffered bool) error {
	return &server.AuthError{User: "x", PasswordOffered: passwordOffered, Err: errors.New("ssh: unable to authenticate")}
}

// Повторная настройка: ключ уже пускает — пароль не спрашивается.
func TestConnectForSetupByKey(t *testing.T) {
	d := &dialScript{key: hostKey(t), fn: func(o server.DialOptions, n int) error {
		if o.User == "dev" && o.Signer != nil {
			return nil
		}
		return authFail(true)
	}}
	o, key := setupEnv(t, d)
	cfg := config.Config{Addr: "203.0.113.10:22"}
	ui := &recUI{}
	_, primary, err := o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, ui)
	if err != nil || primary || ui.asked != 0 {
		t.Fatalf("err=%v primary=%v asked=%d", err, primary, ui.asked)
	}
	if cfg.HostKey == "" {
		t.Error("отпечаток сервера не запомнен")
	}
}

// Первый компьютер: вход по паролю root.
func TestConnectForSetupByPassword(t *testing.T) {
	d := &dialScript{key: hostKey(t), fn: func(o server.DialOptions, n int) error {
		if o.User == "root" && o.Password == "secret" {
			return nil
		}
		return authFail(true)
	}}
	o, key := setupEnv(t, d)
	cfg := config.Config{Addr: "203.0.113.10:22"}
	ui := &recUI{password: "secret"}
	_, primary, err := o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, ui)
	if err != nil || !primary || ui.asked != 1 {
		t.Fatalf("err=%v primary=%v asked=%d calls=%v", err, primary, ui.asked, d.calls)
	}
}

// Второй компьютер на сервере, который пускает root по паролю: сервер уже
// настраивал claudebox — компьютер не первый и настройку Claude не переносит.
func TestConnectForSetupByPasswordSetUpBefore(t *testing.T) {
	d := &dialScript{key: hostKey(t), fn: func(o server.DialOptions, n int) error {
		if o.User == "root" && o.Password == "secret" {
			return nil
		}
		return authFail(true)
	}, prep: func(l *server.Local) {
		devHome := filepath.Join(l.Home, "dev")
		os.MkdirAll(filepath.Join(devHome, ".claudebox", "bin"), 0o755)
		os.WriteFile(filepath.Join(l.Bin, "getent"), []byte("#!/bin/bash\necho 'dev:x:1000:1000::"+devHome+":/bin/bash'\n"), 0o755)
	}}
	o, key := setupEnv(t, d)
	cfg := config.Config{Addr: "203.0.113.10:22"}
	_, primary, err := o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, &recUI{password: "secret"})
	if err != nil || primary {
		t.Fatalf("err=%v primary=%v — второй компьютер считается первым", err, primary)
	}
}

// «Пароль не подошёл».
func TestConnectForSetupWrongPassword(t *testing.T) {
	d := &dialScript{key: hostKey(t), fn: func(o server.DialOptions, n int) error { return authFail(true) }}
	o, key := setupEnv(t, d)
	cfg := config.Config{Addr: "203.0.113.10:22"}
	_, _, err := o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, &recUI{password: "bad"})
	var p *Problem
	if !errors.As(err, &p) || p.What != "Пароль не подошёл" {
		t.Fatalf("%v", err)
	}
}

// К36: сервер уже настроен (пароль не принимает) — показывается ключ и команда
// для веб-консоли, программа ждёт и продолжает сама, когда ключ добавлен.
func TestConnectForSetupNewComputerWaitsForKey(t *testing.T) {
	old := newComputerPoll
	newComputerPoll = 10 * time.Millisecond
	defer func() { newComputerPoll = old }()
	added := 0
	d := &dialScript{key: hostKey(t), fn: func(o server.DialOptions, n int) error {
		if o.Password != "" {
			return authFail(false) // сервер пароль не предлагает
		}
		if o.User == "dev" && n >= 3 {
			added++
			if added > 2 { // ключ добавили не сразу
				return nil
			}
		}
		return authFail(false)
	}}
	o, key := setupEnv(t, d)
	cfg := config.Config{Addr: "203.0.113.10:22"}
	ui := &recUI{password: "whatever"}
	_, primary, err := o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, ui)
	if err != nil || primary {
		t.Fatalf("err=%v primary=%v", err, primary)
	}
	if !strings.Contains(ui.shown, "claudebox add-computer '"+key.Public+"'") || !strings.Contains(ui.shown, "echo '"+key.Public+"' >> /home/dev/.ssh/authorized_keys") {
		t.Fatalf("показано: %q", ui.shown)
	}
	if !strings.Contains(ui.text(), "Ключ этого компьютера добавлен") {
		t.Errorf("ui: %s", ui.text())
	}
	// Ctrl+C во время ожидания — понятная остановка с тем, что делать.
	d.fn = func(o server.DialOptions, n int) error { return authFail(false) }
	ui.interruptAfter = 50 * time.Millisecond
	_, _, err = o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, ui)
	var p *Problem
	if !errors.As(err, &p) || !strings.Contains(p.What, "отменено") || p.Do == "" {
		t.Fatalf("отмена: %v", err)
	}
}

// Сервер не отвечает и сменившийся отпечаток — остановка с объяснением.
func TestConnectForSetupErrors(t *testing.T) {
	d := &dialScript{key: hostKey(t), fn: func(o server.DialOptions, n int) error {
		return &server.UnreachableError{Addr: o.Addr, Err: errors.New("i/o timeout")}
	}}
	o, key := setupEnv(t, d)
	cfg := config.Config{Addr: "203.0.113.10:22"}
	_, _, err := o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, &recUI{})
	if err == nil || !strings.Contains(err.Error(), "Сервер не отвечает по адресу 203.0.113.10") || !strings.Contains(err.Error(), "проверь адрес в письме провайдера") {
		t.Fatalf("%v", err)
	}
	other := hostKey(t)
	cfg.HostKey = sshkeys.FormatKey(other)
	d.fn = func(o server.DialOptions, n int) error { return nil }
	ui := &recUI{confirm: false}
	_, _, err = o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, ui)
	if err == nil || !strings.Contains(err.Error(), "Отпечаток сервера изменился") || cfg.HostKey != sshkeys.FormatKey(other) {
		t.Fatalf("без подтверждения: %v, отпечаток %q", err, cfg.HostKey)
	}
	if !strings.Contains(strings.Join(ui.lines, "\n"), "переустанавливал") {
		t.Fatalf("не спросили о переустановке: %v", ui.lines)
	}
}

// Сервер переустановлен по тому же адресу: ученик подтверждает — старый
// отпечаток забыт, сервер настраивается как новый (по паролю root).
func TestConnectForSetupReinstalledServer(t *testing.T) {
	d := &dialScript{key: hostKey(t), fn: func(o server.DialOptions, n int) error {
		if o.Password == "" {
			return &server.AuthError{User: o.User, PasswordOffered: true, Err: errors.New("no key")}
		}
		return nil
	}}
	o, key := setupEnv(t, d)
	cfg := config.Config{Addr: "203.0.113.10:22", HostKey: sshkeys.FormatKey(hostKey(t)), Primary: true, ClaudeSynced: true, SetupDone: true}
	ui := &recUI{confirm: true, password: "root-pass"}
	srv, primary, err := o.connectForSetup(context.Background(), cfg.Addr, key, &cfg, ui)
	if err != nil || srv == nil || !primary {
		t.Fatalf("%v %v", err, primary)
	}
	if cfg.HostKey != sshkeys.FormatKey(d.key) || cfg.ClaudeSynced || cfg.SetupDone {
		t.Fatalf("настройка не сброшена под новый сервер: %+v", cfg)
	}
}

// К5: неподдерживаемая система — остановка с перечнем поддерживаемых.
func TestCheckOS(t *testing.T) {
	// Новые выпуски проходят без правки списка.
	for _, ok := range []OSInfo{
		{"ubuntu", "22.04", "", "aarch64"}, {"ubuntu", "24.04", "", "x86_64"}, {"ubuntu", "26.04", "Ubuntu 26.04 LTS", "x86_64"}, {"ubuntu", "28.04", "", "x86_64"},
		{"debian", "12", "", "x86_64"}, {"debian", "13", "", "x86_64"}, {"debian", "14", "", "aarch64"},
	} {
		if err := CheckOS(ok); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	err := CheckOS(OSInfo{"centos", "9", "CentOS Stream 9", "x86_64"})
	var p *Problem
	if !errors.As(err, &p) || !strings.Contains(p.What, "CentOS Stream 9") || !strings.Contains(p.Do, "Ubuntu 22.04 и новее, Debian 12 и новее") || !strings.Contains(p.Do, "ничего не изменено") {
		t.Fatalf("%v", err)
	}
	// Старые выпуски и Debian testing без VERSION_ID.
	for _, old := range []OSInfo{{"ubuntu", "20.04", "Ubuntu 20.04 LTS", "x86_64"}, {"debian", "11", "", "x86_64"}, {"debian", "", "Debian GNU/Linux forky/sid", "x86_64"}} {
		err := CheckOS(old)
		if !errors.As(err, &p) || !strings.Contains(p.What, "не подходит") {
			t.Errorf("%+v принята: %v", old, err)
		}
	}
	if err := CheckOS(OSInfo{"ubuntu", "24.04", "", "riscv64"}); err == nil {
		t.Fatal("riscv64 принят")
	}
}

// К6: мало памяти — предупреждение с рекомендуемой конфигурацией, без остановки.
func TestWarnFacts(t *testing.T) {
	ui := &recUI{}
	warnFacts(ui, "os=ubuntu-24.04 arch=x86_64 mem_mb=3900 cpus=2 disk_gb=40")
	txt := ui.text()
	if !strings.Contains(txt, "меньше 8 ГБ") || !strings.Contains(txt, "16 ГБ памяти") || !strings.Contains(txt, "продолжается") {
		t.Fatalf("%s", txt)
	}
	ui = &recUI{}
	warnFacts(ui, "mem_mb=15900 cpus=8 disk_gb=200")
	if ui.text() != "" {
		t.Fatalf("лишнее предупреждение: %s", ui.text())
	}
}

func TestNormalizeAddr(t *testing.T) {
	cases := map[string]string{
		"203.0.113.10":            "203.0.113.10:22",
		" root@203.0.113.10 ":     "203.0.113.10:22",
		"ssh://root@1.2.3.4:2222": "1.2.3.4:2222",
		"vps.example.com":         "vps.example.com:22",
		"2001:db8::1":             "[2001:db8::1]:22",
	}
	for in, want := range cases {
		got, err := NormalizeAddr(in)
		if err != nil || got != want {
			t.Errorf("%q → %q (%v), ждали %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "привет", "1.2.3.4:99999", "localhost"} {
		if _, err := NormalizeAddr(bad); err == nil {
			t.Errorf("принят адрес %q", bad)
		}
	}
}

func TestConsoleCommandIsShort(t *testing.T) {
	k := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl claudebox-laptop"
	if c := ConsoleCommand(k); len(c) > 160 {
		t.Fatalf("команда для консоли длинная: %d", len(c))
	}
}

// К7, история 7: про открытый наружу контейнер ученика сказано, что написать
// при его пересоздании.
func TestKeptContainerNote(t *testing.T) {
	got := KeptContainerNote("/wg-easy|51820:51820/udp,51821:51821/tcp,|/opt/wg/docker-compose.yml")
	for _, want := range []string{"wg-easy", "0.0.0.0:51820:51820/udp", "0.0.0.0:51821:51821/tcp", "/opt/wg/docker-compose.yml"} {
		if !strings.Contains(got, want) {
			t.Errorf("нет %q: %s", want, got)
		}
	}
	got = KeptContainerNote("/vpn|1194:1194/udp,|")
	if !strings.Contains(got, "docker run -p 0.0.0.0:1194:1194/udp") {
		t.Errorf("без compose: %s", got)
	}
}
