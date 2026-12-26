package edits

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// Errors that say why a file operation was refused.
var (
	ErrExists      = errors.New("name already exists")
	ErrNotEmpty    = errors.New("folder is not empty")
	ErrInvalidName = errors.New("name not allowed on OneDrive")
	ErrChanged     = errors.New("changed on OneDrive since the last refresh")
)

// Drive is the part of OneDrive needed to change names and folders.
// *graph.Client implements it.
type Drive interface {
	Item(ctx context.Context, id string) (graph.DriveItem, error)
	CreateFolder(ctx context.Context, parentID, name string) (graph.DriveItem, error)
	Move(ctx context.Context, id, parentID, name string) (graph.DriveItem, error)
	Delete(ctx context.Context, id, cTag string) error
}

// localPrefix starts the ID of a file that OneDrive does not have yet.
const localPrefix = "local-"

func isLocal(id string) bool { return strings.HasPrefix(id, localPrefix) }

// Exclusive runs fn while no rename, deletion or folder creation is under way.
// Metadata refreshes need it: a listing fetched before such a change and
// applied after it would undo it here until the next refresh.
func (e *Edits) Exclusive(fn func() error) error {
	e.structure.Lock()
	defer e.structure.Unlock()
	return fn()
}

// Resolve returns the current ID of the item once known as id. A new file
// changes ID when OneDrive receives it, and so does a file renamed over
// another, but the kernel keeps using the node it already has.
func (e *Edits) Resolve(id string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.resolve(id)
}

func (e *Edits) resolve(id string) string {
	for {
		next, ok := e.renamed[id]
		if !ok {
			return id
		}
		id = next
	}
}

// OriginalID is the inverse of Resolve: the first ID, in this run, of the item
// now known as id. The filesystem derives inode numbers from it, so a file
// keeps its number when its ID changes.
func (e *Edits) OriginalID(id string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.originalID(id)
}

func (e *Edits) originalID(id string) string {
	if first, ok := e.original[id]; ok {
		return first
	}
	return id
}

// changeID records that the item id is now newID. e.mu must be held.
func (e *Edits) changeID(id, newID string) {
	e.original[newID] = e.originalID(id)
	e.renamed[id] = newID
}

// Create makes an empty file called name in the folder parentID and opens it.
// It exists only here until an Uploader sends it.
func (e *Edits) Create(ctx context.Context, parentID, name string) (*Handle, state.Item, error) {
	if !validName(name) {
		return nil, state.Item{}, ErrInvalidName
	}
	now := e.cfg.Now()
	item := state.Item{ID: localPrefix + rand.Text(), ParentID: parentID, Name: name, ModTime: now}

	e.mu.Lock()
	defer e.mu.Unlock()
	path := e.path(item.ID)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, state.Item{}, err
	}
	err = e.cfg.State.InTx(ctx, func(tx *state.Store) error {
		if _, err := tx.Child(ctx, parentID, name); err == nil {
			return ErrExists
		} else if !errors.Is(err, state.ErrNotFound) {
			return err
		}
		if err := tx.PutItem(ctx, item); err != nil {
			return err
		}
		return tx.MarkPending(ctx, item.ID, "", now)
	})
	if err != nil {
		_ = f.Close()
		_ = os.Remove(path) // empty and unused; report the real error
		return nil, state.Item{}, err
	}
	wc := &workingCopy{id: item.ID, item: item, writers: 1, pending: true}
	e.copies[item.ID] = wc
	// Marked, so closing the file restarts the wait before the upload.
	return &Handle{edits: e, wc: wc, file: f, marked: true}, item, nil
}

// CreateFolder creates a folder on OneDrive.
func (e *Edits) CreateFolder(ctx context.Context, parentID, name string) (state.Item, error) {
	if !validName(name) || isTrash(name) {
		return state.Item{}, ErrInvalidName
	}
	e.structure.Lock()
	defer e.structure.Unlock()
	created, err := e.cfg.Remote.CreateFolder(ctx, parentID, name)
	if hasStatus(err, http.StatusConflict) {
		return state.Item{}, ErrExists
	}
	if err != nil {
		return state.Item{}, err
	}
	item := toItem(created, parentID, name)
	item.IsFolder = true
	return item, e.cfg.State.PutItem(context.WithoutCancel(ctx), item)
}

// Remove deletes a file, here and on OneDrive, where it goes to the recycle
// bin. If OneDrive has a version not seen here yet, it returns ErrChanged and
// deletes nothing.
func (e *Edits) Remove(ctx context.Context, id string) error {
	if done, err := e.removeLocal(ctx, id); done || err != nil {
		return err
	}
	e.structure.Lock()
	defer e.structure.Unlock()
	id = e.Resolve(id)
	known, err := e.knownVersion(ctx, id)
	if err != nil {
		return err
	}
	if err := e.deleteRemote(ctx, id, known); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.forget(context.WithoutCancel(ctx), id)
}

// removeLocal deletes a file OneDrive does not have. It reports false if the
// file is not one of those.
func (e *Edits) removeLocal(ctx context.Context, id string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	id = e.resolve(id)
	if !isLocal(id) {
		return false, nil
	}
	return true, e.forget(context.WithoutCancel(ctx), id)
}

// forget removes a file from the state together with its working copy. Handles
// still open keep working on a file that no longer has a name. e.mu must be
// held.
func (e *Edits) forget(ctx context.Context, id string) error {
	err := e.cfg.State.InTx(ctx, func(tx *state.Store) error {
		if err := tx.DropPending(ctx, id); err != nil {
			return err
		}
		return tx.DeleteItem(ctx, id)
	})
	if err != nil {
		return err
	}
	wc := e.copies[id]
	if wc == nil {
		return nil
	}
	wc.dropped = true
	delete(e.copies, id)
	return os.Remove(e.path(id))
}

// knownVersion returns the cTag of the last version of the file seen here.
func (e *Edits) knownVersion(ctx context.Context, id string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if wc := e.copies[id]; wc != nil {
		return wc.base, nil
	}
	item, err := e.cfg.State.Item(ctx, id)
	return item.CTag, err
}

// deleteRemote deletes the file if known is still its version on OneDrive.
func (e *Edits) deleteRemote(ctx context.Context, id, known string) error {
	remote, err := e.cfg.Remote.Item(ctx, id)
	if hasStatus(err, http.StatusNotFound) {
		return nil // already gone
	}
	if err != nil {
		return err
	}
	if remote.CTag != known {
		return ErrChanged
	}
	// The cTag also covers a change made after the check above.
	err = e.cfg.Remote.Delete(ctx, id, known)
	switch {
	case hasStatus(err, http.StatusNotFound):
		return nil
	case hasStatus(err, http.StatusPreconditionFailed):
		return ErrChanged
	}
	return err
}

// RemoveFolder deletes an empty folder. A folder that has something on
// OneDrive not seen here yet is not empty either.
func (e *Edits) RemoveFolder(ctx context.Context, id string) error {
	e.structure.Lock()
	defer e.structure.Unlock()
	children, err := e.cfg.State.Children(ctx, id)
	if err != nil {
		return err
	}
	if len(children) > 0 {
		return ErrNotEmpty
	}
	remote, err := e.cfg.Remote.Item(ctx, id)
	switch {
	case hasStatus(err, http.StatusNotFound):
		return e.cfg.State.DeleteItem(context.WithoutCancel(ctx), id)
	case err != nil:
		return err
	case remote.Folder != nil && remote.Folder.ChildCount > 0:
		return ErrNotEmpty
	}
	if err := e.cfg.Remote.Delete(ctx, id, ""); err != nil && !hasStatus(err, http.StatusNotFound) {
		return err
	}
	return e.cfg.State.DeleteItem(context.WithoutCancel(ctx), id)
}

// Rename moves the item to the folder parentID with the given name. If a file
// has that name already and replace is true, it gets the content of the moved
// one but stays the same item on OneDrive, with its history and sharing: this
// is how most editors save.
func (e *Edits) Rename(ctx context.Context, id, parentID, name string, replace bool) error {
	if !validName(name) {
		return ErrInvalidName
	}
	if done, err := e.renameLocal(ctx, id, parentID, name, replace); done || err != nil {
		return err
	}

	e.structure.Lock()
	defer e.structure.Unlock()
	id = e.Resolve(id)
	target, err := e.cfg.State.Child(ctx, parentID, name)
	switch {
	case err == nil && target.ID != id:
		return e.replaceWithRemote(ctx, id, target, replace)
	case err != nil && !errors.Is(err, state.ErrNotFound):
		return err
	}

	_, err = e.cfg.Remote.Move(ctx, id, parentID, name)
	if hasStatus(err, http.StatusConflict) {
		return ErrExists
	}
	if err != nil {
		return err
	}
	return e.setName(context.WithoutCancel(ctx), id, parentID, name)
}

// setName changes the item's folder and name in the state.
func (e *Edits) setName(ctx context.Context, id, parentID, name string) error {
	return e.cfg.State.InTx(ctx, func(tx *state.Store) error {
		item, err := tx.Item(ctx, id)
		if err != nil {
			return err
		}
		item.ParentID, item.Name = parentID, name
		return tx.PutItem(ctx, item)
	})
}

// renameLocal renames a file OneDrive does not have. It reports false if the
// file is not one of those.
func (e *Edits) renameLocal(ctx context.Context, id, parentID, name string, replace bool) (bool, error) {
	ctx = context.WithoutCancel(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	id = e.resolve(id)
	if !isLocal(id) {
		return false, nil
	}
	target, err := e.cfg.State.Child(ctx, parentID, name)
	switch {
	case errors.Is(err, state.ErrNotFound) || err == nil && target.ID == id:
		return true, e.setName(ctx, id, parentID, name)
	case err != nil:
		return true, err
	case !replace || target.IsFolder:
		return true, ErrExists
	}
	return true, e.replace(ctx, id, target)
}

// replaceWithRemote renames the item id, which OneDrive has, over target.
func (e *Edits) replaceWithRemote(ctx context.Context, id string, target state.Item, replace bool) error {
	item, err := e.cfg.State.Item(ctx, id)
	if err != nil {
		return err
	}
	if !replace || item.IsFolder || target.IsFolder {
		return ErrExists
	}
	h, err := e.OpenWrite(ctx, id) // makes sure its content is here
	if err != nil {
		return err
	}
	known, err := e.knownVersion(ctx, id)
	if err != nil {
		return errors.Join(err, h.Close())
	}
	ctx = context.WithoutCancel(ctx) // from here on, finish what we start
	e.mu.Lock()
	err = e.replace(ctx, id, target)
	e.mu.Unlock()
	if err := errors.Join(err, h.Close()); err != nil {
		return err
	}
	if err := e.deleteRemote(ctx, id, known); err != nil {
		// Both files exist on OneDrive, so show both.
		return errors.Join(fmt.Errorf("deleting the old file: %w", err), e.cfg.State.PutItem(ctx, item))
	}
	return nil
}

// replace makes the working copy of the file id the new content of target,
// and forgets id. e.mu must be held.
func (e *Edits) replace(ctx context.Context, id string, target state.Item) error {
	wc := e.copies[id]
	if wc == nil {
		return fmt.Errorf("no working copy of %s", id)
	}
	base := target.CTag
	old := e.copies[target.ID]
	if old != nil {
		base = old.base
	}
	// A second name for the content, so that a crash between recording the
	// change and putting it in place leaves it on disk.
	aside := e.path(id) + ".link"
	if err := os.Link(e.path(id), aside); err != nil {
		return err
	}
	err := e.cfg.State.InTx(ctx, func(tx *state.Store) error {
		if err := tx.DropPending(ctx, id); err != nil {
			return err
		}
		if err := tx.DeleteItem(ctx, id); err != nil {
			return err
		}
		return tx.MarkPending(ctx, target.ID, base, e.cfg.Now())
	})
	if err != nil {
		_ = os.Remove(aside) // report the real error
		return err
	}
	if err := os.Rename(aside, e.path(target.ID)); err != nil {
		return err
	}
	if old != nil {
		old.dropped = true
	}
	delete(e.copies, id)
	wc.id, wc.item, wc.base, wc.pending = target.ID, target, base, true
	e.countChange(wc)
	e.copies[target.ID] = wc
	e.changeID(id, target.ID)
	return os.Remove(e.path(id))
}
