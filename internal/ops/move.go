package ops

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"claudebox/internal/pack"
	"claudebox/internal/scripts"
	"claudebox/internal/server"
)

// MovePlan — что и куда переносится; составляется до переноса.
type MovePlan struct {
	Folder string // папка на компьютере
	Name   string // имя проекта на сервере
	Pack   *pack.Plan
	// Need/Free — сколько места нужно и сколько свободно на сервере.
	Need, Free int64
	// Exists — проект с таким именем уже есть на сервере; FreeName —
	// следующее свободное имя «<имя>-2», «<имя>-3»…
	Exists   bool
	FreeName string
	// GitBefore — git status --porcelain на компьютере до переноса (nil —
	// проект не под git или git на компьютере нет).
	GitBefore []string
	// CRLFCheckout — git на компьютере выписывает файлы с CRLF
	// (core.autocrlf=true или core.eol=crlf): CRLF в таких файлах — от
	// checkout, а не правка ученика.
	CRLFCheckout bool
}

// MoveResult — итог переноса.
type MoveResult struct {
	Path string // путь на сервере
	// GitAfter — git status на сервере после переноса; Mismatch — строки,
	// которыми он отличается от компьютерного.
	GitAfter []string
	Mismatch []string
}

// sourceIsWindows — проект переносится с Windows: битов запуска у файлов нет,
// их ставит сервер по режиму в git (в тестах подменяется).
var sourceIsWindows = runtime.GOOS == "windows"

// ErrNameTaken — проект с таким именем уже есть на сервере.
var ErrNameTaken = errors.New("проект с таким именем уже есть на сервере")

// NotEnoughSpaceError — на сервере не хватает места.
type NotEnoughSpaceError struct{ Need, Free int64 }

// As отдаёт ошибку как Problem: что случилось и что делать.
func (e *NotEnoughSpaceError) As(target any) bool {
	p, ok := target.(**Problem)
	if ok {
		*p = &Problem{
			What: fmt.Sprintf("Не хватает места на сервере: нужно %s, свободно %s", FormatBytes(e.Need), FormatBytes(e.Free)),
			Do:   "удали ненужные проекты и образы Docker на сервере (docker system prune) или увеличь диск в панели провайдера",
		}
	}
	return ok
}

func (e *NotEnoughSpaceError) Error() string {
	return fmt.Sprintf("на сервере не хватает места: нужно %s, свободно %s", FormatBytes(e.Need), FormatBytes(e.Free))
}

// spaceNeed — сколько места нужно на сервере под проект: сам проект, 10%
// на служебные файлы и 200 МБ запаса.
func spaceNeed(bytes int64) int64 { return bytes + bytes/10 + 200<<20 }

// PrepareMove составляет план переноса папки: имя, объём, место на сервере,
// занято ли имя, состояние git на компьютере.
func (o *Ops) PrepareMove(ctx context.Context, srv server.Server, folder string) (*MovePlan, error) {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return nil, &Problem{What: "Папки " + folder + " нет", Do: "выбери папку проекта ещё раз"}
	}
	name := filepath.Base(abs)
	if name == "" || name == "." || name == string(filepath.Separator) || strings.HasSuffix(abs, ":\\") {
		return nil, &Problem{What: "Это корень диска, а не папка проекта", Do: "выбери папку проекта"}
	}
	plan := &MovePlan{Folder: abs, Name: name}

	keep := map[string]bool{}
	if git, ok := o.gitLocal(); ok && isGitRoot(abs) {
		if before, err := gitStatus(ctx, git, abs); err == nil {
			plan.GitBefore = before
		}
		plan.CRLFCheckout = gitCRLFCheckout(ctx, git, abs)
		// Папки из списка пропуска, в которых git хранит файлы, переносятся:
		// иначе git status на сервере показал бы их удалёнными.
		if tracked, err := gitTrackedDirs(ctx, git, abs); err == nil {
			keep = tracked
		}
	}
	p, err := pack.Scan(abs, pack.Options{Keep: keep})
	if err != nil {
		return nil, &Problem{What: "Не удалось прочитать папку проекта", Do: "проверь, что папка не открыта в другой программе, и повтори", Detail: err.Error()}
	}
	plan.Pack = p
	plan.Need = spaceNeed(p.Bytes)

	free, err := freeSpace(ctx, srv)
	if err != nil {
		return nil, problem("Не удалось узнать, сколько места на сервере", "повтори перенос; если повторится — запусти claudebox check", err)
	}
	plan.Free = free
	names, err := o.Projects(ctx, srv)
	if err != nil {
		return nil, err
	}
	plan.Exists = contains(names, name)
	plan.FreeName = nextFreeName(name, names)
	return plan, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// nextFreeName — «<имя>-2», «<имя>-3»… первое, которого нет среди names.
func nextFreeName(name string, names []string) string {
	for i := 2; ; i++ {
		n := name + "-" + strconv.Itoa(i)
		if !contains(names, n) {
			return n
		}
	}
}

func freeSpace(ctx context.Context, srv server.Server) (int64, error) {
	out, err := server.Output(ctx, srv, `mkdir -p "$HOME/projects" && df -Pk "$HOME/projects" | awk 'NR==2 {print $4}'`)
	if err != nil {
		return 0, fmt.Errorf("не удалось узнать свободное место на сервере: %w", err)
	}
	kb, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("не удалось узнать свободное место на сервере: %q", out)
	}
	return kb * 1024, nil
}

// Move переносит проект под именем name (обычно plan.Name или plan.FreeName).
// Проект на сервере появляется целиком или не появляется вовсе.
func (o *Ops) Move(ctx context.Context, srv server.Server, plan *MovePlan, name string, progress func(done, total int64)) (*MoveResult, error) {
	if plan.Free < plan.Need {
		return nil, &NotEnoughSpaceError{Need: plan.Need, Free: plan.Free}
	}
	if strings.ContainsAny(name, "/\x00") || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return nil, &Problem{What: "Имя проекта «" + name + "» не подходит для сервера", Do: "переименуй папку и повтори"}
	}
	fromWindows := "0"
	if sourceIsWindows {
		fromWindows = "1"
	}
	crlf := "0"
	if plan.CRLFCheckout {
		crlf = "1"
	}
	cmd := "bash -c " + server.Quote(scripts.ReceiveProject) + " claudebox-receive " +
		server.Quote(base64.StdEncoding.EncodeToString([]byte(name))) + " " + fromWindows + " " + crlf
	var out, errb bytes.Buffer
	err, werr := sendPlan(ctx, srv, cmd, plan.Pack, func(done int64) {
		if progress != nil {
			progress(done, plan.Pack.Bytes)
		}
	}, &out, &errb)
	text := out.String()
	switch {
	case hasEvent(text, "exists"):
		return nil, ErrNameTaken
	case werr != nil:
		return nil, &Problem{What: "Перенос прерван — на сервере ничего не осталось", Do: "запусти перенос ещё раз", Detail: werr.Error()}
	case err != nil || !hasEvent(text, "moved"):
		if ctx.Err() != nil {
			return nil, &Problem{What: "Перенос отменён — на сервере ничего не осталось"}
		}
		detail := strings.TrimSpace(errb.String())
		if err != nil {
			detail += "\n" + err.Error()
		}
		return nil, &Problem{What: "Связь оборвалась во время переноса — на сервере ничего не осталось", Do: "запусти перенос ещё раз, он начнётся заново", Detail: strings.TrimSpace(detail)}
	}
	home, _ := remoteHome(ctx, srv)
	res := &MoveResult{Path: home + "/projects/" + name}
	if after, ok := between(text, "@@status-begin\n", "@@status-end"); ok {
		res.GitAfter = splitLines(after)
		if plan.GitBefore != nil {
			res.Mismatch = statusDiff(plan.GitBefore, res.GitAfter, plan.Pack.Skipped)
		}
	}
	return res, nil
}

func between(s, a, b string) (string, bool) {
	i := strings.Index(s, a)
	if i < 0 {
		return "", false
	}
	rest := s[i+len(a):]
	j := strings.Index(rest, b)
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	sort.Strings(out)
	return out
}

// statusDiff — строки git status, которые есть только с одной стороны.
// Неотслеживаемые папки, которые не переносятся (node_modules и т. п.), не в счёт.
func statusDiff(before, after, skipped []string) []string {
	norm := func(list []string) map[string]bool {
		m := map[string]bool{}
		for _, l := range list {
			if strings.HasPrefix(l, "?? ") {
				p := strings.TrimSuffix(strings.Trim(strings.TrimPrefix(l, "?? "), `"`), "/")
				skip := false
				for _, s := range skipped {
					if pack.HasPrefixDir(p, s) || pack.HasPrefixDir(s, p) {
						skip = true
					}
				}
				if skip {
					continue
				}
			}
			m[l] = true
		}
		return m
	}
	b, a := norm(before), norm(after)
	var diff []string
	for l := range b {
		if !a[l] {
			diff = append(diff, "на компьютере: "+l)
		}
	}
	for l := range a {
		if !b[l] {
			diff = append(diff, "на сервере:    "+l)
		}
	}
	sort.Strings(diff)
	return diff
}

func (o *Ops) gitLocal() (string, bool) {
	if o.Desktop == nil {
		return "", false
	}
	return o.Desktop.Git()
}

func isGitRoot(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
}

// gitCmd — git в папке проекта на компьютере. Только чтение: без
// необязательных блокировок git status не переписывает индекс (К25 — папка
// на компьютере после переезда не изменена).
func gitCmd(ctx context.Context, git, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, git, append([]string{"--no-optional-locks", "-C", dir, "-c", "core.quotepath=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	hideWindow(cmd)
	return cmd
}

// gitCRLFCheckout — git этой папки выписывает текстовые файлы с CRLF.
func gitCRLFCheckout(ctx context.Context, git, dir string) bool {
	get := func(key string) string {
		out, _ := gitCmd(ctx, git, dir, "config", "--get", key).Output()
		return strings.ToLower(strings.TrimSpace(string(out)))
	}
	return get("core.autocrlf") == "true" || get("core.eol") == "crlf"
}

func gitStatus(ctx context.Context, git, dir string) ([]string, error) {
	out, err := gitCmd(ctx, git, dir, "status", "--porcelain").Output()
	if err != nil {
		return nil, err
	}
	return splitLines(string(out)), nil
}

// gitTrackedDirs — папки из списка пропуска, в которых git хранит файлы.
func gitTrackedDirs(ctx context.Context, git, dir string) (map[string]bool, error) {
	out, err := gitCmd(ctx, git, dir, "ls-files", "-z").Output()
	if err != nil {
		return nil, err
	}
	skip := map[string]bool{}
	for _, s := range pack.SkipDirs {
		skip[s] = true
	}
	keep := map[string]bool{}
	for _, f := range strings.Split(string(out), "\x00") {
		parts := strings.Split(f, "/")
		for i := 0; i < len(parts)-1; i++ {
			if skip[parts[i]] {
				keep[strings.Join(parts[:i+1], "/")] = true
				break
			}
		}
	}
	return keep, nil
}
