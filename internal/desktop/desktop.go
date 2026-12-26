// Package desktop tells the desktop environment about changes that programs
// cannot notice by themselves.
package desktop

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
)

// KDE sends KDE's own change notifications, which Dolphin and the file
// dialogs listen to, over D-Bus.
//
// The kernel announces only what local programs change (inotify). What
// arrives from OneDrive would stay unseen until the folder is reloaded.
type KDE struct {
	Busctl func(ctx context.Context, args ...string) error
}

// FolderChanged makes the windows that show the folder at path read it again.
// Without such a window, or without KDE, nothing happens.
func (k *KDE) FolderChanged(ctx context.Context, path string) error {
	// Despite its name, FilesAdded reloads the whole folder, so it also
	// covers files that changed or disappeared.
	folder := (&url.URL{Scheme: "file", Path: path}).String()
	return k.Busctl(ctx, "emit", "/", "org.kde.KDirNotify", "FilesAdded", "s", folder)
}

// Busctl runs systemd's D-Bus tool on the user's bus.
func Busctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "busctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("busctl: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
