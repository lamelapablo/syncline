package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMenu(t *testing.T) {
	m := &Menu{Dir: filepath.Join(t.TempDir(), "kio", "servicemenus"), Exe: `/opt/my "$apps"/100%/a\b/syncline`}
	if err := m.Uninstall(); err != nil {
		t.Errorf("Uninstall() before installing: %v, want nothing to do", err)
	}
	path := filepath.Join(m.Dir, "syncline.desktop")
	for range 2 { // installing again updates it
		if err := m.Install(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := "\nActions=keep;free\n"; !strings.Contains(string(data), want) {
			t.Errorf("menu file =\n%s\nwant it to have %q", data, want)
		}
		// Escaped twice: as a quoted argument, and as text in a desktop file.
		for _, cmd := range []string{"keep", "free"} {
			if want := `Exec="/opt/my \\"\\$apps\\"/100%%/a\\\\b/syncline" ` + cmd + " --notify %F\n"; !strings.Contains(string(data), want) {
				t.Errorf("menu file =\n%s\nwant it to have\n%s", data, want)
			}
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("menu file: %v, %v; want it executable, or KDE refuses to run it", info, err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("menu file still there after Uninstall() (%v)", err)
	}
}
