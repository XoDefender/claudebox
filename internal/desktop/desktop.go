// Package desktop — шов рабочего стола, свой для каждой системы: найти и
// поставить VS Code, где лежат его настройки, открыть папку на сервере,
// окно выбора папки, открыть ссылку в браузере, открыть системный терминал.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"claudebox/internal/sshkeys"
)

// sshAlias — имя сервера в ~/.ssh/config, по которому ходит системный ssh.
const sshAlias = sshkeys.Alias

// Desktop — действия на компьютере ученика.
type Desktop interface {
	// FindCode — путь к командной строке VS Code, если VS Code стоит.
	FindCode() (string, bool)
	// InstallCode ставит VS Code в папку пользователя без прав администратора.
	InstallCode(ctx context.Context, progress func(done, total int64)) (string, error)
	// CodeSettingsPath — файл пользовательских настроек VS Code.
	CodeSettingsPath() string
	// RunCode выполняет командную строку VS Code и возвращает её вывод.
	RunCode(ctx context.Context, cli string, args ...string) (string, error)
	// PickFolder показывает системное окно выбора папки. "" — ученик отменил.
	PickFolder(prompt string) (string, error)
	// OpenURL открывает ссылку в браузере компьютера.
	OpenURL(url string) error
	// OpenTerminal открывает системный терминал с ssh -t claudebox <remoteCmd>.
	OpenTerminal(title, remoteCmd string) error
	// SSHClient — путь к системному OpenSSH-клиенту.
	SSHClient() (string, bool)
	// Git — путь к git, который можно запускать без вопросов системы.
	Git() (string, bool)
}

// ErrNoDesktop — действие недоступно на этой системе.
var ErrNoDesktop = errors.New("на этой системе действие недоступно")

// download скачивает адрес в файл с ходом.
func download(ctx context.Context, url, dst string, progress func(done, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "claudebox")
	client := &http.Client{Timeout: 30 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("загрузка %s: ответ %s", url, resp.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			done += int64(n)
			if progress != nil {
				progress(done, resp.ContentLength)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return rerr
		}
	}
	return f.Close()
}

// exists — файл есть.
func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
