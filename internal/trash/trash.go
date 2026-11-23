// Package trash moves files and folders to the user's trash, following the
// freedesktop.org Trash specification used by KDE, GNOME and others, so
// trashed items show up in Dolphin's trash and can be restored from there.
//
// Specification: https://specifications.freedesktop.org/trash-spec/latest/
package trash

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Trash is a trash directory, with "files" and "info" subdirectories.
type Trash struct {
	Dir string

	now func() time.Time // time.Now if nil; replaced in tests
}

// Home returns the user's home trash: $XDG_DATA_HOME/Trash, usually
// ~/.local/share/Trash.
func Home() (*Trash, error) {
	dataDir := os.Getenv("XDG_DATA_HOME")
	if dataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("finding trash directory: %w", err)
		}
		dataDir = filepath.Join(home, ".local", "share")
	}
	return &Trash{Dir: filepath.Join(dataDir, "Trash")}, nil
}

// Move moves the file or folder at path into the trash. The trash must be
// on the same filesystem as path, which is the case for anything under the
// home directory and the home trash.
func (t *Trash) Move(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(abs); err != nil {
		return err // most likely fs.ErrNotExist: nothing to trash
	}

	filesDir := filepath.Join(t.Dir, "files")
	infoDir := filepath.Join(t.Dir, "info")
	for _, dir := range []string{filesDir, infoDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("creating trash directory: %w", err)
		}
	}

	// The spec reserves a name by creating its .trashinfo file first, with
	// O_EXCL so two programs trashing "report.pdf" at once cannot both win.
	name, info, err := t.reserveName(infoDir, filepath.Base(abs))
	if err != nil {
		return err
	}

	_, werr := fmt.Fprintf(info, "[Trash Info]\nPath=%s\nDeletionDate=%s\n",
		(&url.URL{Path: abs}).EscapedPath(), t.clock().Format("2006-01-02T15:04:05"))
	cerr := info.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(info.Name()) // release the name; the write error matters more
		return fmt.Errorf("writing trash info: %w", err)
	}

	if err := os.Rename(abs, filepath.Join(filesDir, name)); err != nil {
		_ = os.Remove(info.Name())
		return fmt.Errorf("moving to trash: %w", err)
	}
	return nil
}

// reserveName finds a name not yet used in the trash, starting with base and
// then trying "report.2.pdf", "report.3.pdf" and so on, and creates its
// .trashinfo file.
func (t *Trash) reserveName(infoDir, base string) (string, *os.File, error) {
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	for i := 1; i < 10000; i++ {
		name := base
		if i > 1 {
			name = stem + "." + strconv.Itoa(i) + ext
		}
		f, err := os.OpenFile(filepath.Join(infoDir, name+".trashinfo"),
			os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", nil, fmt.Errorf("reserving trash name: %w", err)
		}
		return name, f, nil
	}
	return "", nil, fmt.Errorf("no free trash name for %q", base)
}

func (t *Trash) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}
