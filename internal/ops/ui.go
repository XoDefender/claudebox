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
	// ShowNewComputerKey показывает готовую команду для подключённого
	// компьютера, которая добавляет ключ нового, и запасную — для веб-консоли
	// провайдера, когда подключённого компьютера больше нет.
	ShowNewComputerKey(addCmd, consoleCmd string)
	// Interruptible — контекст, который ученик может прервать (Ctrl+C), не
	// прерывая всю установку: так прерывается ожидание входа в Claude.
	Interruptible(ctx context.Context) (context.Context, context.CancelFunc)
}
