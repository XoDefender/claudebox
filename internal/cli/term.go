package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// Term — ввод и вывод в терминале.
type Term struct {
	in    *bufio.Reader
	out   io.Writer
	tty   bool // и вход, и выход — терминал
	color bool

	mu       sync.Mutex
	restore  *term.State // состояние терминала, которое вернуть при прерывании
	lastProg time.Time
	progLine bool
}

func newTerm() *Term {
	tty := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	return &Term{
		in:    bufio.NewReader(os.Stdin),
		out:   os.Stdout,
		tty:   tty,
		color: tty && os.Getenv("NO_COLOR") == "",
	}
}

const (
	cReset = "\x1b[0m"
	cBold  = "\x1b[1m"
	cDim   = "\x1b[2m"
	cGreen = "\x1b[32m"
	cYell  = "\x1b[33m"
	cRed   = "\x1b[31m"
	cCyan  = "\x1b[36m"
)

func (t *Term) c(code, s string) string {
	if !t.color {
		return s
	}
	return code + s + cReset
}

func (t *Term) endProgress() {
	if t.progLine {
		fmt.Fprint(t.out, "\n")
		t.progLine = false
	}
}

// Println — строка вывода.
func (t *Term) Println(a ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endProgress()
	fmt.Fprintln(t.out, a...)
}

// Printf — форматированный вывод.
func (t *Term) Printf(format string, a ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endProgress()
	fmt.Fprintf(t.out, format, a...)
}

// OK, Warn, Fail, Note — строки с отметками.
func (t *Term) OK(msg string)   { t.Println(t.c(cGreen, "  ✓ ") + indentRest(msg, "    ")) }
func (t *Term) Warn(msg string) { t.Println(t.c(cYell, "  ! ") + indentRest(msg, "    ")) }
func (t *Term) Note(msg string) { t.Println(t.c(cDim, "  · ") + indentRest(msg, "    ")) }
func (t *Term) Fail(msg string) { t.Println(t.c(cRed, "✗ ") + indentRest(msg, "  ")) }

func indentRest(s, ind string) string {
	return strings.ReplaceAll(s, "\n", "\n"+ind)
}

// Progress — строка хода, перерисовывается на месте.
func (t *Term) Progress(label string, done, total int64, fmtBytes func(int64) string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	final := total > 0 && done >= total
	if !final && now.Sub(t.lastProg) < 100*time.Millisecond {
		return
	}
	t.lastProg = now
	if !t.tty {
		if final {
			fmt.Fprintf(t.out, "  %s: %s\n", label, fmtBytes(done))
		}
		return
	}
	line := "  " + label + ": " + fmtBytes(done)
	if total > 0 {
		pct := int(done * 100 / total)
		if pct > 100 {
			pct = 100
		}
		const width = 24
		fill := pct * width / 100
		bar := strings.Repeat("█", fill) + strings.Repeat("░", width-fill)
		line = fmt.Sprintf("  %s %s %3d%%  %s из %s", label, t.c(cCyan, bar), pct, fmtBytes(done), fmtBytes(total))
	}
	fmt.Fprint(t.out, "\r\x1b[2K"+line)
	t.progLine = true
	if final {
		t.endProgress()
	}
}

// ErrNoTTY — вопрос нельзя задать: нет терминала.
var ErrNoTTY = errors.New("нет терминала для вопроса")

// ReadLine читает строку.
func (t *Term) ReadLine(prompt string) (string, error) {
	t.Printf("%s", prompt)
	s, err := t.in.ReadString('\n')
	if err != nil && s == "" {
		return "", err
	}
	return strings.TrimSpace(s), nil
}

// ReadPassword читает пароль без отображения.
func (t *Term) ReadPassword(prompt string) (string, error) {
	if !t.tty {
		return "", ErrNoTTY
	}
	t.Printf("%s", prompt)
	fd := int(os.Stdin.Fd())
	st, _ := term.GetState(fd)
	t.setRestore(st)
	b, err := term.ReadPassword(fd)
	t.setRestore(nil)
	t.Println()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (t *Term) setRestore(st *term.State) {
	t.mu.Lock()
	t.restore = st
	t.mu.Unlock()
}

// Restore возвращает терминал в обычный режим (при прерывании).
func (t *Term) Restore() {
	t.mu.Lock()
	st := t.restore
	t.restore = nil
	t.mu.Unlock()
	if st != nil {
		_ = term.Restore(int(os.Stdin.Fd()), st)
	}
	if t.tty {
		fmt.Fprint(t.out, "\x1b[?25h")
	}
}

// Confirm — вопрос «да/нет». Без терминала — def.
func (t *Term) Confirm(q string, def bool) bool {
	if !t.tty {
		return def
	}
	hint := " [Д/н] "
	if !def {
		hint = " [д/Н] "
	}
	for {
		s, err := t.ReadLine(q + hint)
		if err != nil {
			return def
		}
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "":
			return def
		case "д", "да", "y", "yes", "l": // l — «д» в английской раскладке
			return true
		case "н", "нет", "n", "no":
			return false
		}
		t.Println("  Ответь «д» (да) или «н» (нет).")
	}
}

// WaitEnter ждёт Enter.
func (t *Term) WaitEnter(prompt string) {
	if !t.tty {
		return
	}
	_, _ = t.ReadLine(prompt)
}

// WaitKey ждёт Enter или Ctrl+C. В сыром режиме Ctrl+C — обычная клавиша,
// а не прерывание: закрывается только то, чего ждали, и программа идёт
// дальше (из меню — обратно в меню). Без терминала сразу возвращается.
func (t *Term) WaitKey(prompt string) {
	if !t.tty {
		return
	}
	fd := int(os.Stdin.Fd())
	st, err := term.MakeRaw(fd)
	if err != nil {
		t.WaitEnter(prompt)
		return
	}
	t.setRestore(st)
	defer func() {
		t.setRestore(nil)
		_ = term.Restore(fd, st)
		fmt.Fprint(t.out, "\r\n")
	}()
	fmt.Fprint(t.out, prompt)
	buf := make([]byte, 16)
	for {
		n, err := t.in.Read(buf)
		if err != nil {
			return
		}
		for _, c := range buf[:n] {
			if c == '\r' || c == '\n' || c == 3 || c == 4 {
				return
			}
		}
	}
}

// Choose — выбор пункта стрелками. Без терминала — ошибка. ok=false — выход.
func (t *Term) Choose(header []string, items []string, def int, footer string) (int, bool, error) {
	if !t.tty {
		return 0, false, ErrNoTTY
	}
	fd := int(os.Stdin.Fd())
	st, err := term.MakeRaw(fd)
	if err != nil {
		return 0, false, err
	}
	t.setRestore(st)
	defer func() {
		t.setRestore(nil)
		_ = term.Restore(fd, st)
		fmt.Fprint(t.out, "\x1b[?25h")
	}()
	fmt.Fprint(t.out, "\x1b[?25l")
	cur := def
	if cur < 0 || cur >= len(items) {
		cur = 0
	}
	lines := 0
	draw := func() {
		if lines > 0 {
			fmt.Fprintf(t.out, "\x1b[%dA", lines)
		}
		var b strings.Builder
		for _, h := range header {
			b.WriteString("\r\x1b[2K" + h + "\r\n")
		}
		for i, it := range items {
			if i == cur {
				b.WriteString("\r\x1b[2K" + t.c(cCyan+cBold, "  › "+it) + "\r\n")
			} else {
				b.WriteString("\r\x1b[2K    " + it + "\r\n")
			}
		}
		b.WriteString("\r\x1b[2K" + t.c(cDim, "  "+footer) + "\r\n")
		fmt.Fprint(t.out, b.String())
		lines = len(header) + len(items) + 1
	}
	draw()
	buf := make([]byte, 16)
	for {
		n, err := t.in.Read(buf)
		if err != nil {
			return 0, false, err
		}
		k := buf[:n]
		switch {
		case n == 1 && (k[0] == '\r' || k[0] == '\n'):
			return cur, true, nil
		case n == 1 && (k[0] == 3 || k[0] == 'q' || k[0] == 'Q' || k[0] == 27 || k[0] == 4):
			return 0, false, nil
		case n == 1 && k[0] >= '1' && k[0] <= '9' && int(k[0]-'1') < len(items):
			cur = int(k[0] - '1')
			draw()
			return cur, true, nil
		case n >= 3 && k[0] == 27 && (k[1] == '[' || k[1] == 'O') && k[2] == 'A',
			n == 1 && (k[0] == 'k' || k[0] == 16):
			cur = (cur - 1 + len(items)) % len(items)
		case n >= 3 && k[0] == 27 && (k[1] == '[' || k[1] == 'O') && k[2] == 'B',
			n == 1 && (k[0] == 'j' || k[0] == 14 || k[0] == '\t'):
			cur = (cur + 1) % len(items)
		default:
			continue
		}
		draw()
	}
}
