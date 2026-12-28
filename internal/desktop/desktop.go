// Package desktop tells the desktop environment about changes that programs
// cannot notice by themselves.
package desktop

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"os/exec"
	"strings"
)

// Notifier sends messages to the desktop over D-Bus.
type Notifier struct {
	Busctl func(ctx context.Context, args ...string) error
}

// FolderChanged makes the windows that show the folder at path read it again.
// Without such a window, or without KDE, nothing happens.
//
// The kernel announces only what local programs change (inotify). What
// arrives from OneDrive would stay unseen until the folder is reloaded. So
// this sends KDE's own signal, which Dolphin and the file dialogs listen to.
func (n *Notifier) FolderChanged(ctx context.Context, path string) error {
	// Despite its name, FilesAdded reloads the whole folder, so it also
	// covers files that changed or disappeared.
	folder := (&url.URL{Scheme: "file", Path: path}).String()
	return n.Busctl(ctx, "emit", "/", "org.kde.KDirNotify", "FilesAdded", "s", folder)
}

// noticeTime is how long a notification stays on screen, in milliseconds.
// Desktops such as Plasma keep it in their history after that.
const noticeTime = "10000"

// Conflict shows a notification that the file called name has another version
// on OneDrive, and that the local one was saved as savedAs. It fails if the
// desktop has no program that shows notifications.
func (n *Notifier) Conflict(ctx context.Context, name, savedAs string) error {
	return n.notify(ctx, "dialog-warning", "Conflict in "+name,
		fmt.Sprintf("OneDrive has a different version, so both were kept. Yours is “%s”.", savedAs))
}

// Notice shows a notification about something the user asked for. It fails if
// the desktop has no program that shows notifications.
func (n *Notifier) Notice(ctx context.Context, summary, body string) error {
	return n.notify(ctx, "folder-cloud", summary, body)
}

func (n *Notifier) notify(ctx context.Context, icon, summary, body string) error {
	return n.Busctl(ctx, "call",
		"org.freedesktop.Notifications", "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
		"Notify", "susssasa{sv}i", // the types of the values below
		"Syncline",
		"0", // the notification it replaces: none
		icon, summary,
		html.EscapeString(body), // the standard allows some markup in the body, but not in the summary
		"0", "0",                // no buttons and no hints: the lengths of two empty lists
		noticeTime)
}

// Busctl runs systemd's D-Bus tool on the user's bus.
func Busctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "busctl", append([]string{"--user", "--"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("busctl: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
