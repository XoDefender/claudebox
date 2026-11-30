package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// interrupts — что делает Ctrl+C. Внутри прерываемого участка (ожидание
// входа в Claude, открытый браузер) он отменяет только этот участок; вне —
// возвращает терминал в обычный режим и завершает программу.
//
// Закрытие окна терминала (SIGHUP; на Windows закрытие консоли приходит как
// SIGTERM) и SIGTERM отменяют все участки, дают им прибраться (остановить
// браузер на сервере) и завершают программу.
type interrupts struct {
	mu     sync.Mutex
	nextID int
	stack  []scope
}

type scope struct {
	id     int
	cancel context.CancelFunc
}

func newInterrupts(t *Term) *interrupts {
	in := &interrupts{}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		sig := <-quit
		in.mu.Lock()
		scopes := append([]scope(nil), in.stack...)
		in.mu.Unlock()
		for i := len(scopes) - 1; i >= 0; i-- {
			scopes[i].cancel()
		}
		// Участки убирают за собой (браузер на сервере останавливается) и
		// снимаются со стека; ждём их, но не дольше 20 секунд.
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			in.mu.Lock()
			n := len(in.stack)
			in.mu.Unlock()
			if n == 0 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Restore()
		code := 143
		if sig == syscall.SIGHUP {
			code = 129
		}
		os.Exit(code)
	}()
	go func() {
		for range ch {
			in.mu.Lock()
			var top context.CancelFunc
			if n := len(in.stack); n > 0 {
				top = in.stack[n-1].cancel
				in.stack = in.stack[:n-1]
			}
			in.mu.Unlock()
			if top != nil {
				top()
				continue
			}
			t.Restore()
			fmt.Fprintln(os.Stderr, "\nПрервано.")
			os.Exit(130)
		}
	}()
	return in
}

// Scope — участок, который Ctrl+C прерывает, не завершая программу.
func (in *interrupts) Scope(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	in.mu.Lock()
	in.nextID++
	id := in.nextID
	in.stack = append(in.stack, scope{id: id, cancel: cancel})
	in.mu.Unlock()
	return ctx, func() {
		cancel()
		in.mu.Lock()
		defer in.mu.Unlock()
		for i, s := range in.stack {
			if s.id == id {
				in.stack = append(in.stack[:i], in.stack[i+1:]...)
				return
			}
		}
	}
}
