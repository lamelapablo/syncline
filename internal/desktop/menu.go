package desktop

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Menu adds "Free up space" to the context menu of Dolphin, KDE's file
// manager. Without KDE it has no effect.
type Menu struct {
	Dir string // where KDE looks for the user's menu entries
	Exe string // absolute path of the syncline program
}

// DefaultMenuDir returns $XDG_DATA_HOME/kio/servicemenus, usually
// ~/.local/share/kio/servicemenus.
func DefaultMenuDir() (string, error) {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("finding the menu directory: %w", err)
		}
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "kio", "servicemenus"), nil
}

// Install adds the menu entry, or updates it.
func (m *Menu) Install() error {
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(m.path(), []byte(menu(m.Exe)), 0o755); err != nil {
		return err
	}
	// KDE shows entries that are not executable, but refuses to run them, and
	// WriteFile keeps the mode of a file that existed.
	return os.Chmod(m.path(), 0o755)
}

// Uninstall removes the menu entry, if it is there.
func (m *Menu) Uninstall() error {
	if err := os.Remove(m.path()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (m *Menu) path() string { return filepath.Join(m.Dir, "syncline.desktop") }

// menu returns the definition of the entry. KDE cannot limit it to one folder,
// so it also appears outside OneDrive.
func menu(exe string) string {
	// First as a quoted argument, then as text in a desktop file.
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`, `%`, `%%`).Replace(exe)
	quoted = strings.ReplaceAll(quoted, `\`, `\\`)
	return `# Written by "syncline service install".
[Desktop Entry]
Type=Service
MimeType=application/octet-stream;inode/directory;
Actions=free
X-KDE-Protocols=file
X-KDE-Priority=TopLevel

[Desktop Action free]
Name=Free up space (OneDrive)
Icon=folder-cloud
Exec="` + quoted + `" free --notify %F
`
}
