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
	"sync"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// DefaultDelay is how long a file must be left alone before it is uploaded.
// Editors often save several times in a row.
const DefaultDelay = 2 * time.Second

// maxConflictNames limits how many names are tried for a conflict copy.
const maxConflictNames = 100

// DefaultLargeFile is the size, in bytes, over which files are sent in
// fragments, so that a failed upload can continue where it was.
const DefaultLargeFile = 10 << 20

// Remote is the part of OneDrive an Uploader needs. *graph.Client implements
// it.
type Remote interface {
	Drive
	ReplaceFile(ctx context.Context, id string, r io.Reader, size int64) (graph.DriveItem, error)
	CreateFile(ctx context.Context, parentID, name string, r io.Reader, size int64) (graph.DriveItem, error)

	StartReplace(ctx context.Context, id string) (uploadURL string, err error)
	StartCreate(ctx context.Context, parentID, name string) (uploadURL string, err error)
	SendSession(ctx context.Context, uploadURL string, r io.ReaderAt, size int64, before func(sent int64, last bool) error) (graph.DriveItem, error)
	CancelSession(ctx context.Context, uploadURL string) error

	SetModTime(ctx context.Context, id, cTag string, date time.Time) (graph.DriveItem, error)
}

// Uploader sends local changes to OneDrive. Create one with a literal; it
// must not be copied after its first use.
type Uploader struct {
	Edits     *Edits
	Remote    Remote
	Delay     time.Duration
	LargeFile int64 // DefaultLargeFile if zero

	// OnConflict, if set, is called after a conflict copy was uploaded. Calls
	// may be simultaneous.
	OnConflict func(ctx context.Context, c Conflict)

	// sessions are the unfinished uploads of large files, by item ID. Only
	// Push(Large) uses it.
	sessions map[string]session

	progress progress
}

// Conflict describes a file of which both versions were kept.
type Conflict struct {
	FolderID string
	Name     string // now the version on OneDrive
	SavedAs  string // the name of the local version, in the same folder
}

// session is an upload that can be continued.
type session struct {
	of  string // what is being uploaded; see job.describe
	url string
}

// Size is a class of files that are uploaded together.
type Size int

// Small files are sent whole and Large ones in fragments. Each class has its
// own Push, so that a small file does not wait hours for a large one.
const (
	Small Size = iota
	Large
)

// Reasons to stop an upload before it changes anything on OneDrive.
var (
	errOutdated = errors.New("the file changed here during the upload")
	errConflict = errors.New("the file changed on OneDrive during the upload")
)

// job is one change being uploaded.
type job struct {
	p        state.Pending
	item     state.Item
	wc       *workingCopy
	changes  int // wc.changes when it started
	file     *os.File
	size     int64
	modTime  time.Time
	large    bool
	commit   *commitLock
	conflict *Conflict // set if it became a conflict copy
}

// commitLock holds Edits.structure from the moment OneDrive changes until the
// state says so. A refresh in between would bring back the old version, and
// for a large file, holding it during the whole upload would stop refreshes
// for hours.
type commitLock struct {
	mu     *sync.Mutex
	locked bool
}

func (c *commitLock) lock() {
	if !c.locked {
		c.mu.Lock()
		c.locked = true
	}
}

func (c *commitLock) unlock() {
	if c.locked {
		c.mu.Unlock()
		c.locked = false
	}
}

// Push uploads every change of the given class that is at least Delay old and
// whose file is not open for writing. One failed upload does not stop the
// others; what failed stays pending for the next Push.
//
// Calls for different classes may run at the same time, but not two for the
// same one.
func (u *Uploader) Push(ctx context.Context, class Size) error {
	return u.pushDue(ctx, class, u.Delay)
}

// PushAll uploads every change without waiting for Delay. No other Push may
// be running.
func (u *Uploader) PushAll(ctx context.Context) error {
	return errors.Join(u.pushDue(ctx, Small, 0), u.pushDue(ctx, Large, 0))
}

func (u *Uploader) pushDue(ctx context.Context, class Size, delay time.Duration) error {
	cfg := u.Edits.cfg
	due, err := cfg.State.PendingUploads(ctx, cfg.Now().Add(-delay))
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range due {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if err := u.push(ctx, p, class); err != nil {
			errs = append(errs, fmt.Errorf("uploading %s: %w", p.ItemID, err))
		}
	}
	return errors.Join(errs...)
}

// push uploads one change, if it is of the given class.
func (u *Uploader) push(ctx context.Context, p state.Pending, class Size) error {
	j, err := u.begin(ctx, p, class)
	if j == nil || err != nil {
		return err
	}
	defer u.Edits.end(j)
	u.progress.set(j, 0)
	defer u.progress.remove(j)

	// A conflict found at the end of an upload means deciding again.
	for {
		err = u.send(ctx, j)
		j.commit.unlock()
		if !errors.Is(err, errConflict) {
			break
		}
	}
	if err == nil && j.conflict != nil && u.OnConflict != nil {
		u.OnConflict(ctx, *j.conflict)
	}
	if errors.Is(err, errOutdated) {
		return nil // still pending: the next Push sends what it is now
	}
	return err
}

// begin prepares the upload of p. It returns nil if there is nothing to do now.
func (u *Uploader) begin(ctx context.Context, p state.Pending, class Size) (*job, error) {
	limit := u.LargeFile
	if limit == 0 {
		limit = DefaultLargeFile
	}
	item, err := u.Edits.cfg.State.Item(ctx, p.ItemID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil // deleted here a moment ago
	}
	if err != nil {
		return nil, err
	}
	if localOnly(item.Name) {
		return nil, nil
	}
	return u.Edits.openIdle(p, item, class, limit)
}

// send uploads the change. If the file on OneDrive is not the version the
// change was based on, both versions are kept.
func (u *Uploader) send(ctx context.Context, j *job) error {
	if !j.large {
		j.commit.lock()
		// Waiting for the lock takes a while if a rename or a deletion has
		// it, and that may be of this very file.
		if !u.Edits.unchanged(j) {
			return errOutdated
		}
	}
	if isLocal(j.p.ItemID) {
		return u.sendNew(ctx, j, nil)
	}
	remote, err := u.Remote.Item(ctx, j.p.ItemID)
	switch {
	case hasStatus(err, http.StatusNotFound):
		return u.sendNew(ctx, j, nil)
	case err != nil:
		return err
	case remote.CTag != j.p.BaseCTag:
		return u.sendNew(ctx, j, &remote)
	}

	uploaded, err := u.sendReplacement(ctx, j)
	if err != nil {
		return err
	}
	return u.Edits.finishReplace(j.p, u.keepDate(ctx, j, uploaded))
}

// keepDate gives uploaded, the file j became on OneDrive, the date it has
// here, and returns it updated. With the date of the upload, an editor that
// has the file open would think that another program changed it.
func (u *Uploader) keepDate(ctx context.Context, j *job, uploaded graph.DriveItem) graph.DriveItem {
	dated, err := u.Remote.SetModTime(ctx, uploaded.ID, uploaded.CTag, j.modTime)
	if err != nil {
		// Not serious: the content is there.
		u.Edits.cfg.Logger.Warn("could not keep the date of an uploaded file", "id", uploaded.ID, "err", err)
		return uploaded
	}
	if graph.SameDate(dated.LastModified, j.modTime) {
		dated.LastModified = j.modTime
	}
	uploaded.CTag, uploaded.LastModified = dated.CTag, dated.LastModified
	return uploaded
}

// sendReplacement uploads the change as a new version of its file.
func (u *Uploader) sendReplacement(ctx context.Context, j *job) (graph.DriveItem, error) {
	if !j.large {
		return u.Remote.ReplaceFile(ctx, j.p.ItemID, j.content(), j.size)
	}
	start := func() (string, error) { return u.Remote.StartReplace(ctx, j.p.ItemID) }
	return u.sendLarge(ctx, j, "replace", start, func() error {
		// A long time may have passed since the check in send.
		remote, err := u.Remote.Item(ctx, j.p.ItemID)
		if hasStatus(err, http.StatusNotFound) || err == nil && remote.CTag != j.p.BaseCTag {
			return errConflict
		}
		return err
	})
}

// sendFile uploads the content as a new file.
func (u *Uploader) sendFile(ctx context.Context, j *job, parentID, name string) (graph.DriveItem, error) {
	if !j.large {
		return u.Remote.CreateFile(ctx, parentID, name, j.content(), j.size)
	}
	start := func() (string, error) { return u.Remote.StartCreate(ctx, parentID, name) }
	return u.sendLarge(ctx, j, "create "+parentID+"/"+name, start, func() error { return nil })
}

// sendLarge uploads the content in fragments, continuing an earlier attempt
// at the same upload if there is one. purpose tells uploads of the same
// content apart. lastCheck runs before the fragment that completes the file.
// From then on j.commit is locked.
func (u *Uploader) sendLarge(ctx context.Context, j *job, purpose string, start func() (string, error), lastCheck func() error) (graph.DriveItem, error) {
	id := j.p.ItemID
	before := func(sent int64, last bool) error {
		u.progress.set(j, sent)
		if last {
			j.commit.lock()
		}
		if !u.Edits.unchanged(j) {
			return errOutdated
		}
		if last {
			return lastCheck()
		}
		return nil
	}

	of := j.describe(purpose)
	if s, ok := u.sessions[id]; ok && s.of == of {
		item, err := u.Remote.SendSession(ctx, s.url, j.file, j.size, before)
		if !errors.Is(err, graph.ErrSessionExpired) {
			return item, u.sessionEnded(ctx, id, err)
		}
		delete(u.sessions, id)
	} else if ok {
		u.cancel(ctx, id)
	}

	uploadURL, err := start()
	if err != nil {
		return graph.DriveItem{}, err
	}
	if u.sessions == nil {
		u.sessions = make(map[string]session)
	}
	u.sessions[id] = session{of: of, url: uploadURL}
	item, err := u.Remote.SendSession(ctx, uploadURL, j.file, j.size, before)
	return item, u.sessionEnded(ctx, id, err)
}

// sessionEnded forgets the item's session unless err, the result of sending
// it, leaves something to continue. It returns err.
func (u *Uploader) sessionEnded(ctx context.Context, id string, err error) error {
	switch {
	case err == nil, errors.Is(err, graph.ErrSessionExpired):
		delete(u.sessions, id)
	case errors.Is(err, errOutdated), errors.Is(err, errConflict), hasStatus(err, http.StatusConflict):
		u.cancel(ctx, id)
	}
	return err
}

// cancel gives up an unfinished upload. OneDrive discards it by itself after
// some days, so failing to tell it is not serious.
func (u *Uploader) cancel(ctx context.Context, id string) {
	s := u.sessions[id]
	delete(u.sessions, id)
	if err := u.Remote.CancelSession(ctx, s.url); err != nil && !errors.Is(err, graph.ErrSessionExpired) {
		u.Edits.cfg.Logger.Warn("could not cancel an upload", "id", id, "err", err)
	}
}

// describe identifies an upload: a session can only be continued with the
// same content, for the same purpose.
func (j *job) describe(purpose string) string {
	return fmt.Sprintf("%s; change %d; %d bytes", purpose, j.changes, j.size)
}

// content returns a reader over the whole content, always from the start.
func (j *job) content() io.Reader { return io.NewSectionReader(j.file, 0, j.size) }

// sendNew uploads the change as a new file. remote is the version on OneDrive
// it conflicts with, or nil if OneDrive does not have the file: it was created
// here, or deleted there.
func (u *Uploader) sendNew(ctx context.Context, j *job, remote *graph.DriveItem) error {
	cfg := u.Edits.cfg
	parent, name := j.item.ParentID, j.item.Name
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
			candidate = conflictName(name, j.p.ChangedAt.Local(), attempt)
		}
		created, err := u.sendFile(ctx, j, parent, candidate)
		if err != nil && j.large {
			j.commit.unlock() // the next attempt takes long again
		}
		switch {
		case hasStatus(err, http.StatusConflict):
			attempt++
			continue
		case hasStatus(err, http.StatusNotFound) && !errors.Is(err, graph.ErrSessionExpired) && parent != rootID:
			parent = rootID // its folder was deleted too
			continue
		case err != nil:
			return err
		}
		if remote != nil || attempt > 0 {
			cfg.Logger.Warn("a file changed both here and on OneDrive; the local version was saved as a separate file",
				"file", name, "saved as", candidate)
			j.conflict = &Conflict{FolderID: parent, Name: name, SavedAs: candidate}
		} else if !isLocal(j.p.ItemID) {
			cfg.Logger.Warn("a file changed here but was deleted on OneDrive; it was uploaded again", "file", name)
		}
		saved := toItem(u.keepDate(ctx, j, created), parent, candidate)
		if remote != nil {
			return u.Edits.finishCopy(j.p, saved, *remote)
		}
		return u.finishNew(ctx, j.p, j.item, saved)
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

// openIdle opens the working copy of p's file to upload it, if it is of the
// given class. It returns nil if the file is open for writing, because its
// content may be half written, if it is being uploaded already, or if it was
// deleted since the upload was planned.
func (e *Edits) openIdle(p state.Pending, item state.Item, class Size, largeFile int64) (*job, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	wc := e.copies[p.ItemID]
	if wc == nil || wc.writers > 0 || wc.sending {
		return nil, nil
	}
	info, err := os.Stat(e.path(p.ItemID))
	if err != nil {
		return nil, err
	}
	large := info.Size() > largeFile
	if large != (class == Large) {
		return nil, nil
	}
	f, err := os.Open(e.path(p.ItemID))
	if err != nil {
		return nil, err
	}
	wc.sending = true
	return &job{
		p: p, item: item, wc: wc, changes: wc.changes, file: f, size: info.Size(), modTime: info.ModTime(), large: large,
		commit: &commitLock{mu: &e.structure},
	}, nil
}

// end releases what openIdle took.
func (e *Edits) end(j *job) {
	_ = j.file.Close() // only read from
	e.mu.Lock()
	defer e.mu.Unlock()
	j.wc.sending = false
}

// unchanged reports whether the file is still what j started to upload.
func (e *Edits) unchanged(j *job) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !j.wc.dropped && j.wc.changes == j.changes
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
