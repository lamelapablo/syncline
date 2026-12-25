package edits

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// DefaultDelay is how long a file must be left alone before it is uploaded.
// Editors often save several times in a row.
const DefaultDelay = 2 * time.Second

// maxConflictNames limits how many names are tried for a conflict copy.
const maxConflictNames = 100

// Remote is the part of OneDrive an Uploader needs. *graph.Client implements
// it.
type Remote interface {
	Drive
	ReplaceFile(ctx context.Context, id string, r io.Reader, size int64) (graph.DriveItem, error)
	CreateFile(ctx context.Context, parentID, name string, r io.Reader, size int64) (graph.DriveItem, error)
}

// Uploader sends local changes to OneDrive.
//
// Push must not run at the same time as a metadata refresh: a listing fetched
// before an upload and applied after it would bring back the old version.
type Uploader struct {
	Edits  *Edits
	Remote Remote
	Delay  time.Duration
}

// Push uploads every change that is at least Delay old and whose file is not
// open for writing. One failed upload does not stop the others; what failed
// stays pending for the next Push.
func (u *Uploader) Push(ctx context.Context) error {
	cfg := u.Edits.cfg
	due, err := cfg.State.PendingUploads(ctx, cfg.Now().Add(-u.Delay))
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range due {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if err := u.push(ctx, p); err != nil {
			errs = append(errs, fmt.Errorf("uploading %s: %w", p.ItemID, err))
		}
	}
	return errors.Join(errs...)
}

// push uploads one change. If the file on OneDrive is not the version the
// change was based on, both versions are kept.
func (u *Uploader) push(ctx context.Context, p state.Pending) error {
	f, err := u.Edits.openIdle(p.ItemID)
	if f == nil || err != nil {
		return err
	}
	defer func() { _ = f.Close() }() // only read from
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	item, err := u.Edits.cfg.State.Item(ctx, p.ItemID)
	if errors.Is(err, state.ErrNotFound) {
		return nil // deleted here a moment ago
	}
	if err != nil {
		return err
	}
	if localOnly(item.Name) {
		return nil
	}
	// A new reader for every attempt, always from the start.
	content := func() io.Reader { return io.NewSectionReader(f, 0, size) }

	if isLocal(p.ItemID) {
		return u.pushNew(ctx, p, item, nil, content, size)
	}
	remote, err := u.Remote.Item(ctx, p.ItemID)
	switch {
	case hasStatus(err, http.StatusNotFound):
		return u.pushNew(ctx, p, item, nil, content, size)
	case err != nil:
		return err
	case remote.CTag != p.BaseCTag:
		return u.pushNew(ctx, p, item, &remote, content, size)
	}

	uploaded, err := u.Remote.ReplaceFile(ctx, p.ItemID, content(), size)
	if err != nil {
		return err
	}
	return u.Edits.finishReplace(p, uploaded)
}

// pushNew uploads the local version of item as a new file. remote is the
// version on OneDrive it conflicts with, or nil if OneDrive does not have the
// file: it was created here, or deleted there.
func (u *Uploader) pushNew(ctx context.Context, p state.Pending, item state.Item, remote *graph.DriveItem, content func() io.Reader, size int64) error {
	cfg := u.Edits.cfg
	parent, name := item.ParentID, item.Name
	if remote != nil {
		name = remote.Name
		if remote.ParentReference != nil {
			parent = remote.ParentReference.ID
		}
	}
	rootID, err := cfg.State.RootID(ctx)
	if err != nil {
		return err
	}

	// Attempt 0 is the original name, which a conflicting version has taken.
	attempt := 0
	if remote != nil {
		attempt = 1
	}
	for attempt <= maxConflictNames {
		candidate := name
		if attempt > 0 {
			candidate = conflictName(name, cfg.Now(), attempt)
		}
		created, err := u.Remote.CreateFile(ctx, parent, candidate, content(), size)
		switch {
		case hasStatus(err, http.StatusConflict):
			attempt++
			continue
		case hasStatus(err, http.StatusNotFound) && parent != rootID:
			parent = rootID // its folder was deleted too
			continue
		case err != nil:
			return err
		}
		if remote != nil || attempt > 0 {
			cfg.Logger.Warn("a file changed both here and on OneDrive; the local version was saved as a separate file",
				"file", name, "saved as", candidate)
		} else if !isLocal(p.ItemID) {
			cfg.Logger.Warn("a file changed here but was deleted on OneDrive; it was uploaded again", "file", name)
		}
		saved := toItem(created, parent, candidate)
		if remote != nil {
			return u.Edits.finishCopy(p, saved, *remote)
		}
		return u.finishNew(ctx, p, item, saved)
	}
	return fmt.Errorf("no free name for a conflict copy of %q", name)
}

// finishNew records that item, which OneDrive did not have, is there now as
// created, and passes on what happened to the file during the upload.
func (u *Uploader) finishNew(ctx context.Context, p state.Pending, item, created state.Item) error {
	now, err := u.Edits.adoptID(p, item, created)
	if errors.Is(err, state.ErrNotFound) {
		// Deleted here, or renamed over another file.
		return u.Remote.Delete(ctx, created.ID, "")
	}
	if err != nil {
		return err
	}
	if now.ParentID != created.ParentID || now.Name != created.Name {
		_, err = u.Remote.Move(ctx, now.ID, now.ParentID, now.Name)
	}
	return err
}

// adoptID replaces the item sent with created, the same file under the ID
// OneDrive gave it, and returns it as it is now: if it was renamed during the
// upload, it keeps the newer name. If it no longer exists, the error is
// state.ErrNotFound.
func (e *Edits) adoptID(p state.Pending, sent, created state.Item) (state.Item, error) {
	ctx := context.Background() // see finishReplace

	e.mu.Lock()
	defer e.mu.Unlock()
	wc := e.copies[p.ItemID]
	if wc == nil {
		return state.Item{}, state.ErrNotFound
	}
	// Both names exist until the state is saved, so a crash loses nothing.
	oldPath, newPath := e.path(p.ItemID), e.path(created.ID)
	if err := os.Link(oldPath, newPath); err != nil {
		return state.Item{}, err
	}
	var done bool
	err := e.cfg.State.InTx(ctx, func(tx *state.Store) (err error) {
		current, err := tx.Item(ctx, p.ItemID)
		if err != nil {
			return err
		}
		if current.ParentID != sent.ParentID || current.Name != sent.Name {
			created.ParentID, created.Name = current.ParentID, current.Name
		}
		if done, err = tx.ClearPending(ctx, p.ItemID, p.Revision); err != nil {
			return err
		}
		if !done {
			if err := tx.MovePending(ctx, p.ItemID, created.ID, created.CTag); err != nil {
				return err
			}
		}
		if err := tx.DeleteItem(ctx, p.ItemID); err != nil {
			return err
		}
		return tx.PutItem(ctx, created)
	})
	if err != nil {
		_ = os.Remove(newPath) // report the real error
		return state.Item{}, err
	}
	delete(e.copies, p.ItemID)
	e.copies[created.ID] = wc
	wc.id, wc.item, wc.base = created.ID, created, created.CTag
	e.changeID(p.ItemID, created.ID)
	if err := os.Remove(oldPath); err != nil {
		e.cfg.Logger.Warn("could not remove a working copy", "id", p.ItemID, "err", err)
	}
	if done {
		e.retire(created.ID, created.ID, created.CTag)
	}
	return created, nil
}

// openIdle opens the item's working copy to upload it. It returns nil if the
// file is open for writing, because its content may be half written, or if it
// was deleted since the upload was planned.
func (e *Edits) openIdle(id string) (*os.File, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	wc := e.copies[id]
	if wc == nil || wc.writers > 0 {
		return nil, nil
	}
	return os.Open(e.path(id))
}

// finishReplace records that p reached OneDrive as a new version of its file.
func (e *Edits) finishReplace(p state.Pending, uploaded graph.DriveItem) error {
	// The upload happened, so record it even if we are being stopped.
	ctx := context.Background()

	e.mu.Lock()
	defer e.mu.Unlock()
	var done bool
	err := e.cfg.State.InTx(ctx, func(tx *state.Store) (err error) {
		if done, err = tx.ClearPending(ctx, p.ItemID, p.Revision); err != nil {
			return err
		}
		if !done {
			// Saved again during the upload: that change builds on this version.
			if err := tx.RebasePending(ctx, p.ItemID, uploaded.CTag); err != nil {
				return err
			}
		}
		item, err := tx.Item(ctx, p.ItemID)
		if err != nil {
			return err
		}
		item.CTag, item.Size, item.ModTime = uploaded.CTag, uploaded.Size, uploaded.LastModified
		return tx.PutItem(ctx, item)
	})
	if errors.Is(err, state.ErrNotFound) {
		return nil // deleted here during the upload, and on OneDrive as well
	}
	if err != nil {
		return err
	}
	wc := e.copies[p.ItemID]
	if wc == nil {
		return nil // its content was moved to another file meanwhile
	}
	wc.base = uploaded.CTag
	if done {
		e.retire(p.ItemID, p.ItemID, uploaded.CTag)
	}
	return nil
}

// finishCopy records that p reached OneDrive as a conflict copy, created.
// remote is the version of the original file there.
func (e *Edits) finishCopy(p state.Pending, created state.Item, remote graph.DriveItem) error {
	ctx := context.Background() // see finishReplace

	e.mu.Lock()
	defer e.mu.Unlock()
	var done bool
	err := e.cfg.State.InTx(ctx, func(tx *state.Store) (err error) {
		if err := tx.PutItem(ctx, created); err != nil {
			return err
		}
		if done, err = tx.ClearPending(ctx, p.ItemID, p.Revision); err != nil || !done {
			// If it was saved again meanwhile, the newer change conflicts too.
			return err
		}
		original, err := tx.Item(ctx, p.ItemID)
		if err != nil {
			return err
		}
		return tx.PutItem(ctx, toItem(remote, original.ParentID, original.Name))
	})
	if err != nil {
		return err
	}
	if done {
		e.retire(p.ItemID, created.ID, created.CTag)
	}
	return nil
}

// retire marks the item's working copy as uploaded, as version ctag of the
// item newID. Unless a program has it open for writing, the copy moves to the
// cache. e.mu must be held.
func (e *Edits) retire(id, newID, ctag string) {
	wc := e.copies[id]
	wc.pending = false
	if wc.writers > 0 {
		return // release removes it
	}
	delete(e.copies, id)
	if err := e.cfg.Cache.Adopt(newID, ctag, e.path(id)); err != nil {
		// Not serious: OneDrive has the content, so it can be downloaded.
		e.cfg.Logger.Warn("could not keep the uploaded content in the cache", "id", newID, "err", err)
		if err := os.Remove(e.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			e.cfg.Logger.Warn("could not remove a working copy", "id", id, "err", err)
		}
	}
}

// toItem converts a file from Graph to what the state stores, in the given
// folder and with the given name.
func toItem(d graph.DriveItem, parentID, name string) state.Item {
	return state.Item{ID: d.ID, ParentID: parentID, Name: name, Size: d.Size, ModTime: d.LastModified, CTag: d.CTag}
}

// conflictName returns the name for a conflict copy of name made at now, such
// as "notes (conflict 2026-12-25).txt". From the second attempt on, it is
// numbered.
func conflictName(name string, now time.Time, attempt int) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" { // a dotfile such as .bashrc: all name, no extension
		base, ext = name, ""
	}
	mark := "conflict " + now.Format(time.DateOnly)
	if attempt > 1 {
		mark = fmt.Sprintf("%s %d", mark, attempt)
	}
	return fmt.Sprintf("%s (%s)%s", base, mark, ext)
}

// hasStatus reports whether err is a Graph error with the given HTTP status.
func hasStatus(err error, status int) bool {
	var apiErr *graph.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == status
}
