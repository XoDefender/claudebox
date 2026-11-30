package pack

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestScanAndWrite(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"a.txt": "a", "sub/b.txt": "bb", "node_modules/x": "x", "sub/.next/y": "y",
		"vendor/node_modules/keep.js": "k", ".DS_Store": "d", ".git/HEAD": "ref",
	}
	for p, b := range files {
		os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(b), 0o644)
	}
	os.Symlink("a.txt", filepath.Join(root, "link"))
	p, err := Scan(root, Options{Keep: map[string]bool{"vendor/node_modules": true}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"node_modules", "sub/.next"}; !equal(p.Skipped, want) {
		t.Fatalf("пропущено %v", p.Skipped)
	}
	var buf bytes.Buffer
	var last int64
	if err := p.Write(&buf, "p/", func(d int64) { last = d }); err != nil {
		t.Fatal(err)
	}
	if last != p.Bytes || p.Bytes != int64(len("a")+len("bb")+len("k")+len("ref")) {
		t.Fatalf("байты %d/%d", last, p.Bytes)
	}
	tr := tar.NewReader(&buf)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Name == "p/link" && (h.Typeflag != tar.TypeSymlink || h.Linkname != "a.txt") {
			t.Errorf("ссылка: %+v", h)
		}
	}
	if names[len(names)-1] != DoneMarker {
		t.Fatalf("последняя запись %q", names[len(names)-1])
	}
	sort.Strings(names)
	want := []string{".claudebox-done", "p/.git/", "p/.git/HEAD", "p/a.txt", "p/link", "p/sub/", "p/sub/b.txt", "p/vendor/", "p/vendor/node_modules/", "p/vendor/node_modules/keep.js"}
	if !equal(names, want) {
		t.Fatalf("записи %v", names)
	}
}

// Файл стал короче, чем при подсчёте, — понятная ошибка, а не битый поток.
func TestWriteFileShrunk(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "f"), []byte("long content"), 0o644)
	p, _ := Scan(root, Options{})
	os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o644)
	if err := p.Write(io.Discard, "p/", nil); err == nil {
		t.Fatal("ждали ошибку")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
