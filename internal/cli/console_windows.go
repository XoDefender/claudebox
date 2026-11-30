//go:build windows

package cli

import (
	"os"

	"golang.org/x/sys/windows"
)

// prepareConsole включает в консоли Windows UTF-8 (русские буквы) и
// управляющие последовательности (цвета, меню стрелками).
func prepareConsole() {
	_ = windows.SetConsoleOutputCP(65001)
	_ = windows.SetConsoleCP(65001)
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		h := windows.Handle(f.Fd())
		var mode uint32
		if windows.GetConsoleMode(h, &mode) == nil {
			_ = windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.ENABLE_PROCESSED_OUTPUT)
		}
	}
}
