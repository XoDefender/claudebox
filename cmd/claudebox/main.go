// claudebox — программа на компьютере ученика: одной командой превращает
// купленный зарубежный VPS в рабочее место с Claude Code и даёт меню для
// работы с ним.
package main

import (
	"os"

	"claudebox/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
