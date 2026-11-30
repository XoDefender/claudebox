package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// DialOptions — как входить на сервер встроенным клиентом SSH.
type DialOptions struct {
	Addr     string     // хост:порт
	User     string     // root или dev
	Signer   ssh.Signer // вход по ключу, если не nil
	Password string     // вход по паролю, если не пусто
	// HostKey — отпечаток, который сервер обязан показать. nil — первый вход:
	// принимается любой, а увиденный отдаётся в SeenHostKey.
	HostKey     ssh.PublicKey
	SeenHostKey func(ssh.PublicKey)
}

// dialTimeout — сколько ждать ответа сервера при входе.
const dialTimeout = 15 * time.Second

// UnreachableError — до сервера не достучаться по сети.
type UnreachableError struct {
	Addr string
	Err  error
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("сервер %s не отвечает: %v", e.Addr, e.Err)
}
func (e *UnreachableError) Unwrap() error { return e.Err }

// AuthError — сервер не пустил.
type AuthError struct {
	User string
	// PasswordOffered — сервер вообще предлагал вход по паролю.
	PasswordOffered bool
	Err             error
}

func (e *AuthError) Error() string {
	return fmt.Sprintf("сервер не пустил %s: %v", e.User, e.Err)
}
func (e *AuthError) Unwrap() error { return e.Err }

// HostKeyChangedError — сервер показал не тот отпечаток, что был при первом входе.
type HostKeyChangedError struct {
	Want, Got string
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("отпечаток сервера изменился: был %s, теперь %s", e.Want, e.Got)
}

// SSH — сервер за встроенным клиентом SSH.
type SSH struct {
	client *ssh.Client
	user   string
	stop   chan struct{}
	once   sync.Once
}

// DialSSH входит на сервер.
func DialSSH(ctx context.Context, o DialOptions) (*SSH, error) {
	passwordTried := false
	var auth []ssh.AuthMethod
	if o.Signer != nil {
		auth = append(auth, ssh.PublicKeys(o.Signer))
	}
	if o.Password != "" {
		pw := o.Password
		auth = append(auth,
			ssh.PasswordCallback(func() (string, error) { passwordTried = true; return pw, nil }),
			ssh.KeyboardInteractive(func(name, instr string, qs []string, echos []bool) ([]string, error) {
				ans := make([]string, len(qs))
				for i := range qs {
					passwordTried = true
					ans[i] = pw
				}
				return ans, nil
			}),
		)
	}
	var hostKeyErr error
	cfg := &ssh.ClientConfig{
		User:    o.User,
		Auth:    auth,
		Timeout: dialTimeout,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			if o.HostKey != nil && !bytes.Equal(o.HostKey.Marshal(), key.Marshal()) {
				hostKeyErr = &HostKeyChangedError{Want: ssh.FingerprintSHA256(o.HostKey), Got: ssh.FingerprintSHA256(key)}
				return hostKeyErr
			}
			if o.SeenHostKey != nil {
				o.SeenHostKey(key)
			}
			return nil
		},
		HostKeyAlgorithms: []string{
			ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA,
		},
	}
	if o.HostKey != nil {
		cfg.HostKeyAlgorithms = algosFor(o.HostKey.Type())
	}

	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", o.Addr)
	if err != nil {
		return nil, &UnreachableError{Addr: o.Addr, Err: err}
	}
	_ = conn.SetDeadline(time.Now().Add(dialTimeout + 10*time.Second))
	c, chans, reqs, err := ssh.NewClientConn(conn, o.Addr, cfg)
	if err != nil {
		conn.Close()
		if hostKeyErr != nil {
			return nil, hostKeyErr
		}
		if strings.Contains(err.Error(), "unable to authenticate") || strings.Contains(err.Error(), "no supported methods remain") {
			return nil, &AuthError{User: o.User, PasswordOffered: passwordTried, Err: err}
		}
		return nil, &UnreachableError{Addr: o.Addr, Err: err}
	}
	_ = conn.SetDeadline(time.Time{})
	s := &SSH{client: ssh.NewClient(c, chans, reqs), user: o.User, stop: make(chan struct{})}
	go s.keepalive()
	return s, nil
}

// algosFor — алгоритмы ключа сервера, которые надо просить, чтобы сервер
// показал именно запомненный ключ.
func algosFor(keyType string) []string {
	if keyType == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	return []string{keyType}
}

func (s *SSH) keepalive() {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			done := make(chan error, 1)
			go func() {
				_, _, err := s.client.SendRequest("keepalive@openssh.com", true, nil)
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					s.Close()
					return
				}
			case <-time.After(60 * time.Second):
				s.Close()
				return
			case <-s.stop:
				return
			}
		}
	}
}

// User — пользователь соединения.
func (s *SSH) User() string { return s.user }

// Run выполняет команду в отдельном канале.
func (s *SSH) Run(ctx context.Context, cmd string, stdin io.Reader, stdout, stderr io.Writer) error {
	sess, err := s.client.NewSession()
	if err != nil {
		return &UnreachableError{Addr: s.client.RemoteAddr().String(), Err: err}
	}
	defer sess.Close()
	if stdin != nil {
		sess.Stdin = stdin
	}
	var errTail tailBuffer
	sess.Stdout = orDiscard(stdout)
	sess.Stderr = io.MultiWriter(orDiscard(stderr), &errTail)
	if err := sess.Start(cmd); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGTERM)
		sess.Close()
		return ctx.Err()
	case err := <-done:
		if err == nil {
			return nil
		}
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			return &ExitError{Code: ee.ExitStatus(), Stderr: errTail.String()}
		}
		var missing *ssh.ExitMissingError
		if errors.As(err, &missing) {
			return &UnreachableError{Addr: s.client.RemoteAddr().String(), Err: errors.New("связь оборвалась во время команды")}
		}
		return err
	}
}

// Dial открывает соединение к адресу на стороне сервера (туннель).
func (s *SSH) Dial(ctx context.Context, addr string) (net.Conn, error) {
	return s.client.DialContext(ctx, "tcp", addr)
}

// Close закрывает соединение.
func (s *SSH) Close() error {
	s.once.Do(func() { close(s.stop) })
	return s.client.Close()
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// tailBuffer хранит последние 8 КБ вывода — для текста ошибки.
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 8192 {
		t.b = t.b[len(t.b)-8192:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
