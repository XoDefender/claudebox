// Package pack собирает поток tar из папки на лету, без лишних папок, и
// считает объём заранее — для проверки места и хода переноса.
package pack

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// SkipDirs — папки, которые пересобираются сами и не переносятся.
var SkipDirs = []string{"node_modules", ".next", ".nuxt", ".turbo", ".cache", "__pycache__", "venv", ".venv"}

// SkipFiles — служебные файлы систем, которые не переносятся.
var SkipFiles = []string{".DS_Store", "Thumbs.db"}

// Entry — файл, папка или ссылка в потоке.
type Entry struct {
	Rel    string // путь от корня, через /
	Abs    string // откуда читать файл; пусто — Root/Rel
	Size   int64
	Mode   fs.FileMode
	MTime  int64
	Link   string // цель символической ссылки
	IsDir  bool
	IsLink bool
}

// Plan — что будет передано.
type Plan struct {
	Root    string
	Entries []Entry
	Bytes   int64    // объём содержимого файлов
	Skipped []string // пропущенные папки (относительные пути)
}

// Options — настройки сборки.
type Options struct {
	// Keep — относительные пути папок, которые не пропускать, даже если имя
	// из SkipDirs (например, node_modules под git).
	Keep map[string]bool
	// SkipDirs/SkipFiles — свои списки; nil — списки по умолчанию.
	SkipDirs  []string
	SkipFiles []string
}

// Scan обходит папку и составляет план. Ссылки не разворачиваются.
func Scan(root string, o Options) (*Plan, error) {
	skipD := toSet(o.SkipDirs, SkipDirs)
	skipF := toSet(o.SkipFiles, SkipFiles)
	p := &Plan{Root: root}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("не читается %s: %w", path, err)
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if skipD[name] && !o.Keep[rel] {
				p.Skipped = append(p.Skipped, rel)
				return filepath.SkipDir
			}
		} else if skipF[name] {
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("не читается %s: %w", path, err)
		}
		e := Entry{Rel: rel, Mode: info.Mode().Perm(), MTime: info.ModTime().Unix()}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return fmt.Errorf("не читается ссылка %s: %w", path, err)
			}
			e.IsLink, e.Link = true, filepath.ToSlash(target)
		case info.IsDir():
			e.IsDir = true
		case info.Mode().IsRegular():
			e.Size = info.Size()
			p.Bytes += e.Size
		default:
			return nil // сокеты, каналы, устройства — не переносятся
		}
		if runtime.GOOS == "windows" {
			// На Windows нет битов запуска: их ставит сервер по режиму в git.
			if e.IsDir {
				e.Mode = 0o755
			} else {
				e.Mode = 0o644
			}
		}
		p.Entries = append(p.Entries, e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(p.Skipped)
	return p, nil
}

func toSet(list, def []string) map[string]bool {
	if list == nil {
		list = def
	}
	m := map[string]bool{}
	for _, s := range list {
		m[s] = true
	}
	return m
}

// DoneMarker — последняя запись потока: без неё сервер считает поток оборванным.
const DoneMarker = ".claudebox-done"

// Write пишет поток tar: записи плана под префиксом prefix (например, "p/"),
// затем отметку конца. progress получает число переданных байт содержимого.
func (p *Plan) Write(w io.Writer, prefix string, progress func(done int64)) error {
	tw := tar.NewWriter(w)
	var done int64
	for _, e := range p.Entries {
		hdr := &tar.Header{
			Name:    prefix + e.Rel,
			Mode:    int64(e.Mode),
			ModTime: unixTime(e.MTime),
			Format:  tar.FormatPAX,
		}
		switch {
		case e.IsDir:
			hdr.Typeflag = tar.TypeDir
			hdr.Name += "/"
		case e.IsLink:
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = e.Link
		default:
			hdr.Typeflag = tar.TypeReg
			hdr.Size = e.Size
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg || e.Size == 0 {
			continue
		}
		src := e.Abs
		if src == "" {
			src = filepath.Join(p.Root, filepath.FromSlash(e.Rel))
		}
		f, err := os.Open(src)
		if err != nil {
			return fmt.Errorf("не открывается %s: %w", e.Rel, err)
		}
		n, err := io.CopyN(tw, &countingReader{r: f, add: func(k int) {
			done += int64(k)
			if progress != nil {
				progress(done)
			}
		}}, e.Size)
		f.Close()
		if err != nil {
			if errors.Is(err, io.EOF) && n < e.Size {
				return fmt.Errorf("файл %s изменился во время переноса — повтори перенос", e.Rel)
			}
			return err
		}
	}
	if err := tw.WriteHeader(&tar.Header{Name: DoneMarker, Typeflag: tar.TypeReg, Mode: 0o644, Size: 0, Format: tar.FormatPAX}); err != nil {
		return err
	}
	return tw.Close()
}

type countingReader struct {
	r   io.Reader
	add func(int)
}

func (c *countingReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	if n > 0 {
		c.add(n)
	}
	return n, err
}

// HasPrefixDir — путь rel лежит в папке dir (или равен ей).
func HasPrefixDir(rel, dir string) bool {
	return rel == dir || strings.HasPrefix(rel, dir+"/")
}

func unixTime(sec int64) time.Time { return time.Unix(sec, 0) }

// FromFiles — план из отдельных файлов (относительный путь, где лежит,
// размер, права, время): папки на пути к ним добавляются сами, права
// приводятся к обычным для файла (чтение и запись владельцу, исполнение —
// если было).
func FromFiles(files []Entry) *Plan {
	p := &Plan{}
	seenDir := map[string]bool{}
	for _, f := range files {
		parts := strings.Split(f.Rel, "/")
		for i := 1; i < len(parts); i++ {
			d := strings.Join(parts[:i], "/")
			if !seenDir[d] {
				seenDir[d] = true
				p.Entries = append(p.Entries, Entry{Rel: d, IsDir: true, Mode: 0o755, MTime: f.MTime})
			}
		}
		mode := f.Mode & 0o755
		if mode&0o400 == 0 {
			mode = 0o644
		}
		f.Mode = mode | 0o600
		f.IsDir, f.IsLink, f.Link = false, false, ""
		p.Entries = append(p.Entries, f)
		p.Bytes += f.Size
	}
	return p
}

// Files — сколько в плане файлов (без папок).
func (p *Plan) Files() int {
	n := 0
	for _, e := range p.Entries {
		if !e.IsDir {
			n++
		}
	}
	return n
}
