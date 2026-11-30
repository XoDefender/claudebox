package ops

import "context"

// UI — как операция сообщает о ходе. Печатает вызывающий.
type UI interface {
	// Step — начало шага установки с номером.
	Step(n, total int, title string)
	// Info — сделано.
	Info(msg string)
	// Warn — предупреждение; работа идёт дальше.
	Warn(msg string)
	// Note — что сейчас происходит.
	Note(msg string)
	// Progress — ход долгой передачи.
	Progress(label string, done, total int64)
}

// SetupUI — вопросы установки.
type SetupUI interface {
	UI
	// AskPassword спрашивает пароль root сервера.
	AskPassword(host string) (string, error)
	// Confirm задаёт вопрос «да/нет».
	Confirm(question string) bool
	// ShowNewComputerKey показывает строку с ключом нового компьютера и
	// команду для веб-консоли провайдера.
	ShowNewComputerKey(pub, consoleCmd string)
	// Interruptible — контекст, который ученик может прервать (Ctrl+C), не
	// прерывая всю установку: так прерывается ожидание входа в Claude.
	Interruptible(ctx context.Context) (context.Context, context.CancelFunc)
}

// NopUI — UI, который ничего не показывает (тесты, агент).
type NopUI struct{}

func (NopUI) Step(int, int, string)          {}
func (NopUI) Info(string)                    {}
func (NopUI) Warn(string)                    {}
func (NopUI) Note(string)                    {}
func (NopUI) Progress(string, int64, int64) {}
