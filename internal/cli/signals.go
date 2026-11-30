package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
)

// interrupts — что делает Ctrl+C. Внутри прерываемого участка (ожидание
// входа в Claude, открытый браузер) он отменяет только этот участок; вне —
// возвращает терминал в обычный режим и завершает программу.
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
