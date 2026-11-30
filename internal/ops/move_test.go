package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// treeHash — отпечаток папки: пути, режимы и содержимое.
func treeHash(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	var paths []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	})
	sort.Strings(paths)
	for _, p := range paths {
		info, _ := os.Lstat(p)
		h.Write([]byte(p + info.Mode().String()))
		if info.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func makeProject(t *testing.T, dir string) {
	t.Helper()
	write(t, filepath.Join(dir, "package.json"), `{"name":"app"}`)
	write(t, filepath.Join(dir, "src", "index.js"), "console.log(1)\n")
	write(t, filepath.Join(dir, ".env"), "SECRET=1\n")
	write(t, filepath.Join(dir, "Мой файл.txt"), "привет\n")
	for _, skip := range []string{"node_modules/x/index.js", ".next/cache/a", ".nuxt/a", ".turbo/a", ".cache/a",
		"__pycache__/a.pyc", "venv/bin/python", ".venv/bin/python", "packages/ui/node_modules/y.js", ".DS_Store", "src/Thumbs.db"} {
		write(t, filepath.Join(dir, skip), "skip")
	}
	gitRun(t, dir, nil, "init", "-q")
	write(t, filepath.Join(dir, ".gitignore"), "node_modules\n.next\n.nuxt\n.turbo\n.cache\n__pycache__\nvenv\n.venv\n.env\n.DS_Store\nThumbs.db\n")
	gitRun(t, dir, nil, "add", "-A")
	gitRun(t, dir, nil, "commit", "-q", "-m", "init")
}

// К23, К25: состав переноса, .git и .env на месте, лишнего нет, папка на
// компьютере не изменена.
func TestMoveTransfersProjectWithoutRebuildables(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "work", "app")
	makeProject(t, proj)
	before := treeHash(t, proj)

	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Exists || plan.Name != "app" {
		t.Fatalf("plan: %+v", plan)
	}
	var lastDone, lastTotal int64
	res, err := e.ops.Move(ctx, e.srv, plan, plan.Name, func(done, total int64) { lastDone, lastTotal = done, total })
	if err != nil {
		t.Fatal(err)
	}
	if lastTotal == 0 || lastDone != lastTotal {
		t.Errorf("ход переноса: %d из %d", lastDone, lastTotal)
	}
	dst := filepath.Join(e.srv.Home, "projects", "app")
	if res.Path != dst {
		t.Errorf("путь на сервере %q, ждали %q", res.Path, dst)
	}
	for _, want := range []string{"package.json", "src/index.js", ".env", ".git/HEAD", ".gitignore", "Мой файл.txt"} {
		if !exists(filepath.Join(dst, want)) {
			t.Errorf("на сервере нет %s", want)
		}
	}
	for _, skip := range []string{"node_modules", ".next", ".nuxt", ".turbo", ".cache", "__pycache__", "venv", ".venv",
		"packages/ui/node_modules", ".DS_Store", "src/Thumbs.db"} {
		if exists(filepath.Join(dst, skip)) {
			t.Errorf("на сервер попало %s", skip)
		}
	}
	if read(t, filepath.Join(dst, ".env")) != "SECRET=1\n" {
		t.Error(".env на сервере не тот")
	}
	if after := treeHash(t, proj); after != before {
		t.Error("папка на компьютере изменилась")
	}
	if len(res.Mismatch) != 0 {
		t.Errorf("git status разошёлся: %v", res.Mismatch)
	}
	entries, _ := os.ReadDir(filepath.Join(e.srv.Home, ".claudebox", "incoming"))
	if len(entries) != 0 {
		t.Errorf("во временной папке остался мусор: %d", len(entries))
	}
}

// К26: занятое имя не перезаписывается, рядом кладётся «<имя>-2».
func TestMoveDoesNotOverwriteExistingProject(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "app")
	write(t, filepath.Join(proj, "a.txt"), "computer\n")
	serverApp := filepath.Join(e.srv.Home, "projects", "app")
	write(t, filepath.Join(serverApp, "a.txt"), "server work\n")
	write(t, filepath.Join(e.srv.Home, "projects", "app-2", "x"), "taken\n")

	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Exists || plan.FreeName != "app-3" {
		t.Fatalf("Exists=%v FreeName=%q", plan.Exists, plan.FreeName)
	}
	if _, err := e.ops.Move(ctx, e.srv, plan, plan.Name, nil); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("ждали ErrNameTaken, получили %v", err)
	}
	if got := read(t, filepath.Join(serverApp, "a.txt")); got != "server work\n" {
		t.Fatalf("серверный проект изменён: %q", got)
	}
	if _, err := e.ops.Move(ctx, e.srv, plan, plan.FreeName, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(e.srv.Home, "projects", "app-3", "a.txt")); got != "computer\n" {
		t.Fatalf("app-3: %q", got)
	}
	if got := read(t, filepath.Join(serverApp, "a.txt")); got != "server work\n" {
		t.Fatalf("серверный проект изменён: %q", got)
	}
}

// К27: обрыв потока не оставляет полупроекта; повторный перенос проходит с начала.
func TestMoveIsAtomicOnBrokenStream(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "big")
	for i := 0; i < 50; i++ {
		write(t, filepath.Join(proj, "dir", strings.Repeat("f", 3)+string(rune('a'+i%26))+string(rune('a'+i/26))), strings.Repeat("x", 20000))
	}
	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	broken := &breakingServer{Server: e.srv, limit: 300000}
	_, err = e.ops.Move(ctx, broken, plan, plan.Name, nil)
	var p *Problem
	if !errors.As(err, &p) {
		t.Fatalf("ждали Problem, получили %v", err)
	}
	if exists(filepath.Join(e.srv.Home, "projects", "big")) {
		t.Fatal("на сервере остался полупроект под именем проекта")
	}
	entries, _ := os.ReadDir(filepath.Join(e.srv.Home, ".claudebox", "incoming"))
	if len(entries) != 0 {
		t.Errorf("временная папка не убрана: %d", len(entries))
	}
	plan, err = e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Exists {
		t.Fatal("после обрыва имя считается занятым")
	}
	if _, err := e.ops.Move(ctx, e.srv, plan, plan.Name, nil); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(filepath.Join(e.srv.Home, "projects", "big", "dir"))
	if len(files) != 50 {
		t.Fatalf("после повторного переноса файлов %d", len(files))
	}
}

// Обрыв ровно на границе файла (поток без отметки конца) тоже не даёт полупроекта.
func TestMoveWithoutDoneMarkerLeavesNothing(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "p")
	write(t, filepath.Join(proj, "a"), "a")
	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	plan.Pack.Entries = plan.Pack.Entries[:0] // пустой поток: только отметка
	// Поток без отметки: обрезаем после первых 512 байт (заголовок отметки не дойдёт целиком).
	broken := &breakingServer{Server: e.srv, limit: 100}
	if _, err := e.ops.Move(ctx, broken, plan, plan.Name, nil); err == nil {
		t.Fatal("ждали ошибку")
	}
	if exists(filepath.Join(e.srv.Home, "projects", "p")) {
		t.Fatal("проект появился без отметки конца")
	}
}

// К28: места не хватает — отказ до начала переноса, со словами сколько нужно и сколько есть.
func TestMoveRefusesWithoutSpace(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "app")
	write(t, filepath.Join(proj, "a"), strings.Repeat("x", 1<<20))
	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Free <= 0 || plan.Need < plan.Pack.Bytes {
		t.Fatalf("Free=%d Need=%d", plan.Free, plan.Need)
	}
	plan.Free = 100 << 20
	_, err = e.ops.Move(ctx, e.srv, plan, plan.Name, nil)
	var ns *NotEnoughSpaceError
	if !errors.As(err, &ns) {
		t.Fatalf("ждали NotEnoughSpaceError, получили %v", err)
	}
	if !strings.Contains(err.Error(), "нужно") || !strings.Contains(err.Error(), "свободно 100 МБ") {
		t.Errorf("сообщение: %s", err)
	}
	if exists(filepath.Join(e.srv.Home, "projects", "app")) {
		t.Fatal("перенос начался")
	}
}

// К24: git status на сервере совпадает с компьютерным для проекта с Windows:
// файлы с CRLF из-за core.autocrlf приводятся к LF, права на запуск — по git.
func TestMoveGitStatusMatchesForWindowsProject(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "winapp")
	write(t, filepath.Join(proj, "run.sh"), "#!/bin/bash\necho hi\n")
	write(t, filepath.Join(proj, "README.md"), "line1\nline2\n")
	write(t, filepath.Join(proj, "src", "app.js"), "a\nb\n")
	write(t, filepath.Join(proj, "logo.bin"), "\x00\x01\r\n\x02")
	write(t, filepath.Join(proj, "crlf-in-git.txt"), "kept\r\n")
	write(t, filepath.Join(proj, ".gitattributes"), "*.bat text eol=crlf\n")
	write(t, filepath.Join(proj, "start.bat"), "@echo off\r\necho hi\r\n")
	os.Chmod(filepath.Join(proj, "run.sh"), 0o755)
	gitRun(t, proj, nil, "init", "-q")
	gitRun(t, proj, nil, "add", "-A")
	gitRun(t, proj, nil, "commit", "-q", "-m", "init")

	// Как после клона на Windows: core.autocrlf=true в общих настройках git
	// компьютера, рабочие файлы выписаны с CRLF (и с этим размером в индексе),
	// бита запуска нет, core.filemode=false в репозитории.
	global := filepath.Join(e.computer, "gitconfig")
	write(t, global, "[core]\n\tautocrlf = true\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	gitRun(t, proj, nil, "config", "core.filemode", "false")
	for _, f := range []string{"run.sh", "README.md", "src/app.js", "logo.bin", "crlf-in-git.txt", "start.bat"} {
		os.Remove(filepath.Join(proj, f))
	}
	gitRun(t, proj, nil, "checkout", "--", ".")
	if got := read(t, filepath.Join(proj, "README.md")); got != "line1\r\nline2\r\n" {
		t.Fatalf("подготовка: README.md выписан как %q", got)
	}
	os.Chmod(filepath.Join(proj, "run.sh"), 0o644)
	write(t, filepath.Join(proj, "src", "app.js"), "a\r\nb\r\nchanged\r\n") // настоящая правка
	write(t, filepath.Join(proj, "new.txt"), "untracked\r\n")

	local := gitRun(t, proj, nil, "status", "--porcelain")
	if !strings.Contains(local, " M src/app.js") || strings.Contains(local, "README.md") {
		t.Fatalf("подготовка: статус на компьютере %q", local)
	}

	old := sourceIsWindows
	sourceIsWindows = true
	defer func() { sourceIsWindows = old }()

	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	if plan.GitBefore == nil {
		t.Fatal("статус git на компьютере не снят")
	}
	res, err := e.ops.Move(ctx, e.srv, plan, plan.Name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Mismatch) != 0 {
		t.Fatalf("git status разошёлся:\n%s\nкомпьютер: %v\nсервер: %v", strings.Join(res.Mismatch, "\n"), plan.GitBefore, res.GitAfter)
	}
	dst := filepath.Join(e.srv.Home, "projects", "winapp")
	if got := read(t, filepath.Join(dst, "run.sh")); got != "#!/bin/bash\necho hi\n" {
		t.Errorf("run.sh на сервере: %q", got)
	}
	if info, _ := os.Stat(filepath.Join(dst, "run.sh")); info.Mode()&0o100 == 0 {
		t.Error("run.sh на сервере не исполняемый")
	}
	if got := read(t, filepath.Join(dst, "src", "app.js")); got != "a\nb\nchanged\n" {
		t.Errorf("app.js на сервере: %q", got)
	}
	if got := read(t, filepath.Join(dst, "logo.bin")); got != "\x00\x01\r\n\x02" {
		t.Errorf("двоичный файл изменён: %q", got)
	}
	if got := read(t, filepath.Join(dst, "crlf-in-git.txt")); got != "kept\r\n" {
		t.Errorf("файл, который в git с CRLF, изменён: %q", got)
	}
	if got := read(t, filepath.Join(dst, "start.bat")); got != "@echo off\r\necho hi\r\n" {
		t.Errorf("файл с eol=crlf в атрибутах изменён: %q", got)
	}
	// Сервер проверяется своим git, без настроек компьютера.
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(e.computer, "none"))
	srvStatus := gitRun(t, dst, nil, "status", "--porcelain")
	if strings.TrimSpace(srvStatus) != strings.TrimSpace(local) {
		t.Errorf("статус на сервере %q, на компьютере %q", srvStatus, local)
	}
}

// К24: на Windows без core.autocrlf CRLF в файле — правка ученика; файл
// переезжает как есть, и git status на сервере показывает ту же правку.
func TestMoveGitStatusMatchesForWindowsWithoutAutocrlf(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(e.computer, "none"))
	proj := filepath.Join(e.computer, "plain")
	write(t, filepath.Join(proj, "notes.txt"), "a\nb\n")
	write(t, filepath.Join(proj, "same.txt"), "x\n")
	gitRun(t, proj, nil, "init", "-q")
	gitRun(t, proj, nil, "add", "-A")
	gitRun(t, proj, nil, "commit", "-q", "-m", "init")
	write(t, filepath.Join(proj, "notes.txt"), "a\r\nb\r\n") // ученик сохранил с CRLF
	local := gitRun(t, proj, nil, "status", "--porcelain")
	if !strings.Contains(local, " M notes.txt") {
		t.Fatalf("подготовка: %q", local)
	}
	old := sourceIsWindows
	sourceIsWindows = true
	defer func() { sourceIsWindows = old }()
	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	if plan.CRLFCheckout {
		t.Fatal("CRLF при checkout без core.autocrlf")
	}
	// core.eol=crlf без core.autocrlf=true замену не включает.
	gitRun(t, proj, nil, "config", "core.eol", "crlf")
	if p2, err := e.ops.PrepareMove(ctx, e.srv, proj); err != nil || p2.CRLFCheckout {
		t.Fatalf("core.eol=crlf включил замену: %v", err)
	}
	gitRun(t, proj, nil, "config", "--unset", "core.eol")
	res, err := e.ops.Move(ctx, e.srv, plan, plan.Name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Mismatch) != 0 || len(res.GitAfter) != 1 {
		t.Fatalf("mismatch %v, после %v", res.Mismatch, res.GitAfter)
	}
	if got := read(t, filepath.Join(e.srv.Home, "projects", "plain", "notes.txt")); got != "a\r\nb\r\n" {
		t.Errorf("правка концов строк потеряна: %q", got)
	}
}

// К24 для проекта с macOS: режимы файлов как есть, статус совпадает.
func TestMoveGitStatusMatchesForMacProject(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "macapp")
	write(t, filepath.Join(proj, "run.sh"), "#!/bin/bash\n")
	os.Chmod(filepath.Join(proj, "run.sh"), 0o755)
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	gitRun(t, proj, nil, "init", "-q")
	gitRun(t, proj, nil, "add", "-A")
	gitRun(t, proj, nil, "commit", "-q", "-m", "init")
	write(t, filepath.Join(proj, "a.txt"), "a\nb\n")
	write(t, filepath.Join(proj, "b.txt"), "new\n")
	gitRun(t, proj, nil, "add", "b.txt")
	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.ops.Move(ctx, e.srv, plan, plan.Name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Mismatch) != 0 || len(res.GitAfter) != 2 {
		t.Fatalf("mismatch %v, after %v", res.Mismatch, res.GitAfter)
	}
	if info, _ := os.Stat(filepath.Join(e.srv.Home, "projects", "macapp", "run.sh")); info.Mode()&0o100 == 0 {
		t.Error("run.sh потерял бит запуска")
	}
}

// К25: перенос не пишет в .git на компьютере — даже когда git status
// обычно обновил бы индекс (время файла изменилось, содержимое нет).
func TestMoveDoesNotWriteLocalGitIndex(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "idx")
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	gitRun(t, proj, nil, "init", "-q")
	gitRun(t, proj, nil, "add", "-A")
	gitRun(t, proj, nil, "commit", "-q", "-m", "init")
	later := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(proj, "a.txt"), later, later)
	idx := filepath.Join(proj, ".git", "index")
	before, _ := os.ReadFile(idx)
	infoBefore, _ := os.Stat(idx)
	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.Move(ctx, e.srv, plan, plan.Name, nil); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(idx)
	infoAfter, _ := os.Stat(idx)
	if !bytes.Equal(before, after) || !infoBefore.ModTime().Equal(infoAfter.ModTime()) {
		t.Fatal("индекс git на компьютере изменился")
	}
}

// Папка из списка пропуска, которую git хранит, переносится — иначе git
// status на сервере показал бы её удалённой.
func TestMoveKeepsTrackedSkipDirs(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	proj := filepath.Join(e.computer, "vendored")
	write(t, filepath.Join(proj, "node_modules", "lib", "index.js"), "x\n")
	write(t, filepath.Join(proj, "a.js"), "a\n")
	gitRun(t, proj, nil, "init", "-q")
	gitRun(t, proj, nil, "add", "-A")
	gitRun(t, proj, nil, "commit", "-q", "-m", "init")
	plan, err := e.ops.PrepareMove(ctx, e.srv, proj)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.ops.Move(ctx, e.srv, plan, plan.Name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(e.srv.Home, "projects", "vendored", "node_modules", "lib", "index.js")) {
		t.Fatal("node_modules под git не перенесён")
	}
	if len(res.Mismatch) != 0 {
		t.Fatalf("mismatch %v", res.Mismatch)
	}
}

func TestNextFreeName(t *testing.T) {
	if got := nextFreeName("x", []string{"x"}); got != "x-2" {
		t.Fatal(got)
	}
	if got := nextFreeName("x", []string{"x", "x-2", "x-3"}); got != "x-4" {
		t.Fatal(got)
	}
}
