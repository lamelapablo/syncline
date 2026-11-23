package trash

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 23, 19, 40, 5, 0, time.Local)

func newTestTrash(t *testing.T) (*Trash, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Trash")
	return &Trash{Dir: dir, now: func() time.Time { return testNow }}, dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func TestMoveFile(t *testing.T) {
	tr, dir := newTestTrash(t)
	src := filepath.Join(t.TempDir(), "My Docs", "notes.txt")
	writeFile(t, src, "remember")

	if err := tr.Move(src); err != nil {
		t.Fatalf("Move() error = %v", err)
	}

	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("source still exists after Move: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "files", "notes.txt")); got != "remember" {
		t.Errorf("trashed content = %q, want %q", got, "remember")
	}

	info := readFile(t, filepath.Join(dir, "info", "notes.txt.trashinfo"))
	wantPath := "Path=" + strings.ReplaceAll(filepath.ToSlash(src), " ", "%20")
	for _, want := range []string{"[Trash Info]\n", wantPath + "\n", "DeletionDate=2026-11-23T19:40:05\n"} {
		if !strings.Contains(info, want) {
			t.Errorf(".trashinfo =\n%s\nwant it to contain %q", info, want)
		}
	}
}

func TestMoveFolder(t *testing.T) {
	tr, dir := newTestTrash(t)
	src := filepath.Join(t.TempDir(), "Photos")
	writeFile(t, filepath.Join(src, "a.jpg"), "a")

	if err := tr.Move(src); err != nil {
		t.Fatalf("Move() error = %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "files", "Photos", "a.jpg")); got != "a" {
		t.Errorf("trashed folder content = %q, want %q", got, "a")
	}
}

func TestMoveKeepsEarlierTrashedFiles(t *testing.T) {
	tr, dir := newTestTrash(t)
	base := t.TempDir()

	for i, content := range []string{"first", "second", "third"} {
		src := filepath.Join(base, "dir"+string(rune('a'+i)), "report.pdf")
		writeFile(t, src, content)
		if err := tr.Move(src); err != nil {
			t.Fatalf("Move(%s) error = %v", content, err)
		}
	}

	for name, want := range map[string]string{
		"report.pdf":   "first",
		"report.2.pdf": "second",
		"report.3.pdf": "third",
	} {
		if got := readFile(t, filepath.Join(dir, "files", name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		if _, err := os.Stat(filepath.Join(dir, "info", name+".trashinfo")); err != nil {
			t.Errorf("missing .trashinfo for %s: %v", name, err)
		}
	}
}

func TestMoveMissingFile(t *testing.T) {
	tr, dir := newTestTrash(t)

	if err := tr.Move(filepath.Join(t.TempDir(), "nope")); !os.IsNotExist(err) {
		t.Errorf("Move() error = %v, want a not-exist error", err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "info"))
	if len(entries) != 0 {
		t.Errorf("left %d .trashinfo files behind after a failed move", len(entries))
	}
}
