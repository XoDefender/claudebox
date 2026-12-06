//go:build live

// Живой тест скрипта настройки сервера (шов 2): одноразовый Ubuntu с systemd
// в Docker, настоящий SSH. Запуск:
//
//	tools/go test -tags live -run TestLiveSetup -v -timeout 60m ./internal/ops/
//
// Базовый образ — CLAUDEBOX_LIVE_BASE (по умолчанию ubuntu:24.04). До
// установки на «VPS» ставится Docker с контейнером, открытым наружу (как свой
// VPN), — CLAUDEBOX_LIVE_PREDOCKER=0 проверяет установку Docker с нуля.
package ops

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"claudebox/internal/config"
	"claudebox/internal/server"
	"claudebox/internal/sshkeys"
)

const livePassword = "claudebox-root-pass"

type liveUI struct {
	t   *testing.T
	log *liveLog
	// waits — сколько первых прерываемых участков ждать как есть (ожидание
	// ключа нового компьютера); остальные (вход в Claude) прерываются сразу.
	waits *int32
}

// liveLog — что установка сказала ученику.
type liveLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *liveLog) add(s string) {
	if l != nil {
		l.mu.Lock()
		l.lines = append(l.lines, s)
		l.mu.Unlock()
	}
}

func (l *liveLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func (u liveUI) Step(n, total int, title string) { u.t.Logf("[%d/%d] %s", n, total, title) }
func (u liveUI) Info(m string)                   { u.log.add(m); u.t.Log("✓ " + m) }
func (u liveUI) Warn(m string)                   { u.t.Log("! " + m) }
func (u liveUI) Note(m string)                   { u.t.Log("· " + m) }
func (u liveUI) Progress(string, int64, int64)   {}
func (u liveUI) AskPassword(string) (string, error) {
	return livePassword, nil
}
func (u liveUI) Confirm(string) bool { return true }
func (u liveUI) ShowNewComputerKey(pub, cmd string) {
	u.t.Log("ключ нового компьютера: " + pub)
}

// Вход в Claude в живом тесте не ждёт человека: участок сразу прерван — так
// проверяется и К15 (установка заканчивается без входа).
func (u liveUI) Interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	c, cancel := context.WithCancel(ctx)
	if u.waits != nil && atomic.AddInt32(u.waits, -1) >= 0 {
		return c, cancel
	}
	cancel()
	return c, cancel
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startVPS поднимает одноразовый сервер и возвращает его адрес.
func startVPS(t *testing.T) (addr, name string) {
	base := os.Getenv("CLAUDEBOX_LIVE_BASE")
	if base == "" {
		base = "ubuntu:24.04"
	}
	tag := "claudebox-live:" + strings.NewReplacer(":", "-", "/", "-").Replace(base)
	docker(t, "build", "-q", "--build-arg", "BASE="+base, "-t", tag, "testdata/live")
	port := freePort(t)
	name = fmt.Sprintf("claudebox-live-%d", port)
	docker(t, "run", "-d", "--name", name, "--privileged", "--cgroupns=host",
		"-v", "/sys/fs/cgroup:/sys/fs/cgroup:rw", "-v", "/var/lib/docker", "-v", "/var/lib/containerd",
		"--tmpfs", "/run", "--tmpfs", "/run/lock",
		"-p", fmt.Sprintf("127.0.0.1:%d:22", port), tag)
	if os.Getenv("CLAUDEBOX_LIVE_KEEP") == "" {
		t.Cleanup(func() { exec.Command("docker", "rm", "-f", "-v", name).Run() })
	}
	addr = fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			buf := make([]byte, 4)
			c.SetReadDeadline(time.Now().Add(3 * time.Second))
			n, _ := c.Read(buf)
			c.Close()
			if n > 0 && string(buf[:n]) == "SSH-" {
				return addr, name
			}
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("sshd в контейнере не поднялся: %s", docker(t, "logs", name))
	return
}

func liveOps(t *testing.T, comp string) *Ops {
	env, err := DefaultEnv()
	if err != nil {
		t.Fatal(err)
	}
	env.SSHDir = filepath.Join(comp, ".ssh")
	env.ClaudeDir = filepath.Join(comp, ".claude")
	env.Store = config.Store{Dir: filepath.Join(comp, "config")}
	env.Desktop = &fakeDesktop{settings: filepath.Join(comp, "Code", "User", "settings.json"), noSSH: true}
	env.Hostname = "live-pc"
	return New(env)
}

func TestLiveSetup(t *testing.T) {
	t.Setenv("CLAUDEBOX_SKIP_BROWSER", "1")
	addr, vps := startVPS(t)
	t.Logf("сервер: %s (%s)", addr, vps)
	comp := os.Getenv("CLAUDEBOX_LIVE_COMPUTER") // папка «компьютера», если её надо сохранить
	if comp == "" {
		comp = t.TempDir()
	}
	write(t, filepath.Join(comp, ".claude", "skills", "hello", "SKILL.md"), "hello skill\n")
	write(t, filepath.Join(comp, ".claude", "CLAUDE.md"), "# правила\n")
	o := liveOps(t, comp)
	ctx := context.Background()

	// История 7: до установки на сервере в Docker работает свой VPN, открытый
	// наружу.
	preDocker := os.Getenv("CLAUDEBOX_LIVE_PREDOCKER") != "0"
	if preDocker {
		docker(t, "exec", vps, "bash", "-c", `export DEBIAN_FRONTEND=noninteractive
apt-get update -q >/dev/null && apt-get install -y -q docker.io >/dev/null &&
systemctl start docker && docker run -d --name vpn --restart unless-stopped -p 51830:51830/udp busybox sleep 999999 >/dev/null &&
docker port vpn`)
	}
	said := &liveLog{}

	// Оборванная настройка: связь рвётся посреди установки пакетов.
	cut, cancel := context.WithTimeout(ctx, 40*time.Second)
	_, err := o.Setup(cut, addr, liveUI{t: t, log: said})
	cancel()
	if err == nil {
		t.Log("настройка успела закончиться до обрыва")
	} else {
		t.Logf("первый запуск оборван: %v", err)
	}

	// Повторный запуск доводит до конца.
	start := time.Now()
	res, err := o.Setup(ctx, addr, liveUI{t: t, log: said})
	if err != nil {
		var p *Problem
		if errors.As(err, &p) {
			t.Fatalf("%s — %s\n%s", p.What, p.Do, p.Detail)
		}
		t.Fatal(err)
	}
	t.Logf("настройка заняла %s", time.Since(start).Round(time.Second))
	if res.LoggedIn || res.Ready {
		t.Error("вход в Claude не мог пройти без человека")
	}

	dev, err := o.Connect(ctx)
	if err != nil {
		t.Fatalf("вход как dev по ключу: %v", err)
	}
	defer dev.Close()
	run := func(cmd string) string {
		out, err := server.Output(ctx, dev, cmd)
		if err != nil {
			t.Errorf("%s: %v\n%s", cmd, err, out)
		}
		return strings.TrimSpace(out)
	}

	// К9: инструменты у dev без sudo.
	for _, c := range []string{"claude --version", "docker ps", "node -v", "npm -v", "git --version", "ffmpeg -version | head -1", "python3 --version", "tmux -V", "docker compose version || docker-compose version"} {
		t.Logf("%s → %s", c, firstLine(run(c)))
	}

	// К3: вход по паролю и root по SSH выключены.
	cfg, _ := o.Store.Load()
	hk := savedHostKey(cfg.HostKey)
	if _, err := server.DialSSH(ctx, server.DialOptions{Addr: addr, User: "root", Password: livePassword, HostKey: hk}); err == nil {
		t.Error("root по паролю всё ещё входит")
	} else {
		var auth *server.AuthError
		if !errors.As(err, &auth) || auth.PasswordOffered {
			t.Errorf("сервер всё ещё предлагает пароль: %v", err)
		}
	}
	key, _, _ := sshkeys.EnsureKey(o.SSHDir, "x")
	if _, err := server.DialSSH(ctx, server.DialOptions{Addr: addr, User: "root", Signer: key.Signer, HostKey: hk}); err == nil {
		t.Error("root по ключу входит")
	}
	eff := run("sudo sshd -T | grep -Ei '^(passwordauthentication|permitrootlogin|kbdinteractiveauthentication) '")
	t.Logf("sshd: %s", strings.ReplaceAll(eff, "\n", "; "))

	// К3 со стороны компьютера: системный ssh с записанными config и known_hosts.
	if _, err := exec.LookPath("ssh"); err == nil {
		out, err := exec.Command("ssh", "-F", filepath.Join(o.SSHDir, "config"),
			"-o", "UserKnownHostsFile="+filepath.Join(o.SSHDir, "known_hosts"), "-o", "BatchMode=yes",
			"claudebox", "whoami").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "dev" {
			t.Errorf("ssh claudebox: %v %s", err, out)
		}
	}

	// К7: снаружи открыт только SSH и службы из снимка.
	ufw := run("sudo ufw status")
	t.Logf("ufw:\n%s", ufw)
	for _, want := range []string{"Status: active", "22/tcp", "51820/udp", "8443/tcp"} {
		if !strings.Contains(ufw, want) {
			t.Errorf("в ufw нет %q", want)
		}
	}
	if strings.Count(ufw, "51820/udp") > 2 { // v4 + v6
		t.Errorf("правила задвоены:\n%s", ufw)
	}
	if strings.Contains(ufw, "keep sshd") || strings.Contains(ufw, "keep systemd") {
		t.Errorf("SSH записан как служба ученика:\n%s", ufw)
	}

	// К8: порт контейнера — только на петле сервера (и в сети по умолчанию, и в своей сети).
	run("docker pull -q busybox >/dev/null")
	run("docker run -d --name pg -p 5432:5432 busybox sleep 600 >/dev/null")
	run("docker network create cbtest >/dev/null && docker run -d --name app --network cbtest -p 5433:80 busybox sleep 600 >/dev/null")
	ports := run("docker port pg; docker port app")
	t.Logf("порты контейнеров: %s", strings.ReplaceAll(ports, "\n", "; "))
	if strings.Contains(ports, "0.0.0.0") || strings.Contains(ports, "[::]") || !strings.Contains(ports, "127.0.0.1:5432") {
		t.Errorf("порт контейнера открыт наружу: %s", ports)
	}
	if !strings.Contains(ports, "127.0.0.1:5433") {
		t.Errorf("порт контейнера в своей сети открыт наружу: %s", ports)
	}

	// История 7: VPN ученика, открытый до установки, открыт и работает, а
	// установка назвала его и что указать при пересоздании.
	if preDocker {
		vpnPort := run("docker port vpn")
		t.Logf("порт VPN ученика: %s", strings.ReplaceAll(vpnPort, "\n", "; "))
		if !strings.Contains(vpnPort, "0.0.0.0:51830") || run("docker inspect -f '{{.State.Running}}' vpn") != "true" {
			t.Errorf("VPN ученика закрыт или остановлен: %s", vpnPort)
		}
		if s := said.text(); !strings.Contains(s, "контейнер vpn") || !strings.Contains(s, "0.0.0.0:51830:51830/udp") {
			t.Errorf("установка не назвала VPN ученика:\n%s", s)
		}
	}

	// К20: настройка Claude перенесена.
	if run("cat ~/.claude/skills/hello/SKILL.md") != "hello skill" {
		t.Error("скилл не перенесён")
	}

	// Долгая задача: помощник на месте, сессия называется по проекту.
	run("mkdir -p ~/projects/demo")
	if n, err := o.SessionName(ctx, dev, "demo"); err != nil || n != "demo" {
		t.Errorf("имя сессии: %q %v", n, err)
	}
	if !strings.Contains(run("cat ~/.vscode-server/data/Machine/settings.json"), "Claude — долгая задача") {
		t.Error("нет профиля терминала долгой задачи")
	}

	// Повторной настройке снова есть что поменять в daemon.json (как после
	// обновления Docker): контейнеры, созданные учеником после первой
	// настройки, не должны открыться наружу.
	docker(t, "exec", vps, "bash", "-c", `python3 - <<'PY'
import json
p = "/etc/docker/daemon.json"
c = json.load(open(p))
c.pop("default-network-opts", None)
json.dump(c, open(p, "w"))
PY
systemctl restart docker && docker start pg app >/dev/null`)

	// К10: третий запуск на настроенном сервере проходит без ошибок и ничего не ломает.
	if _, err := o.Setup(ctx, addr, liveUI{t: t}); err != nil {
		t.Fatalf("повторная настройка: %v", err)
	}
	if p := run("docker port pg"); strings.Contains(p, "0.0.0.0") || !strings.Contains(p, "127.0.0.1:5432") {
		t.Errorf("повторная настройка открыла наружу контейнер ученика: %s", p)
	}
	if n := run("grep -c claudebox ~/.ssh/authorized_keys"); n != "1" {
		t.Errorf("ключ claudebox в authorized_keys %s раз", n)
	}
	if names := run("docker ps --format '{{.Names}}' | sort | tr '\\n' ' '"); !strings.Contains(names, "app pg") {
		t.Errorf("контейнеры ученика не пережили повторную настройку: %s", names)
	}

	// К36: второй компьютер — пароль не принимается, ключ добавляет первый.
	comp2 := t.TempDir()
	o2 := liveOps(t, comp2)
	key2, _, _ := sshkeys.EnsureKey(o2.SSHDir, sshkeys.Comment(o2.Hostname))
	done := make(chan error, 1)
	go func() {
		waits := int32(1) // ожидание ключа — до конца, вход в Claude — прерван
		_, err := o2.Setup(ctx, addr, liveUI{t: t, waits: &waits})
		done <- err
	}()
	time.Sleep(8 * time.Second)
	if added, _, err := o.AddComputer(ctx, dev, key2.Public); err != nil || !added {
		t.Fatalf("добавить компьютер: %v %v", added, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("второй компьютер: %v", err)
		}
	case <-time.After(15 * time.Minute):
		t.Fatal("второй компьютер не дождался ключа")
	}
	c2, _ := o2.Store.Load()
	if c2.Primary {
		t.Error("второй компьютер считается первым")
	}
	_ = vps
}
