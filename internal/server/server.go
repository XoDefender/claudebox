// Package server — шов сервера: выполнить команду на сервере (с входным
// потоком) и получить вывод и код выхода. Реализации: SSH (настоящий сервер)
// и Local («сервер» во временной папке через локальный bash — для тестов).
package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

// Server выполняет команды bash на сервере.
type Server interface {
	// Run выполняет строку команды в bash на сервере. stdin может быть nil.
	// Ненулевой код выхода — *ExitError.
	Run(ctx context.Context, cmd string, stdin io.Reader, stdout, stderr io.Writer) error
	// Dial открывает TCP-соединение к адресу с точки зрения сервера
	// (например, 127.0.0.1:47300 — порт на петле сервера).
	Dial(ctx context.Context, addr string) (net.Conn, error)
	// User — имя пользователя, от которого идут команды.
	User() string
	Close() error
}

// ExitError — команда завершилась с ненулевым кодом.
type ExitError struct {
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		return fmt.Sprintf("команда на сервере завершилась с кодом %d", e.Code)
	}
	return fmt.Sprintf("команда на сервере завершилась с кодом %d: %s", e.Code, lastLines(msg, 5))
}

// ExitCode возвращает код выхода, если err — *ExitError, иначе -1.
func ExitCode(err error) int {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	return -1
}

// Output выполняет команду и возвращает её stdout. Stderr попадает в ошибку.
func Output(ctx context.Context, s Server, cmd string) (string, error) {
	return OutputIn(ctx, s, cmd, nil)
}

// OutputIn — Output с входным потоком.
func OutputIn(ctx context.Context, s Server, cmd string, stdin io.Reader) (string, error) {
	var out, errb bytes.Buffer
	err := s.Run(ctx, cmd, stdin, &out, &errb)
	if err != nil {
		var ee *ExitError
		if errors.As(err, &ee) && ee.Stderr == "" {
			ee.Stderr = errb.String()
		}
		return out.String(), err
	}
	return out.String(), nil
}

// Quote заключает строку в одинарные кавычки для bash.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
