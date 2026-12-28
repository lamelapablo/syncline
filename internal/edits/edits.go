// Package edits keeps the files changed locally until OneDrive has them.
//
// The first time a file is opened for writing, it gets a working copy: a
// private copy of its content that programs change instead of the cached
// one. The state database records which working copies have changes to send,
// and an Uploader sends them.
package edits

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// Cache holds the contents downloaded from OneDrive. *cache.Cache
// implements it.
type Cache interface {
	Get(ctx context.Context, id, ctag string) (string, error)
	Adopt(id, ctag, src string) error
}

// Config is what Open needs.
type Config struct {
	Dir    string // where working copies live
	State  *state.Store
	Cache  Cache
	Remote Drive
	Now    func() time.Time // time.Now if nil
	Logger *slog.Logger     // nil discards log messages
}

// tempPrefix starts the name of working copies still being made.
const tempPrefix = ".tmp-"

// recoveredPrefix starts the name of files set aside by cleanUp.
const recoveredPrefix = "recovered-"

// lockName is the file that is locked while the folder is in use.
const lockName = "lock"

// ErrInUse means another Syncline is using the edits folder.
var ErrInUse = errors.New("another syncline is already running")

// Edits tracks the working copies. It is safe for concurrent use.
type Edits struct {
	cfg  Config
	lock *os.File
	run  string // tells this run of the program from others

	// structure serializes what changes names and folders on OneDrive. It is
	// held during requests, so it is separate from mu and taken before it.
	structure sync.Mutex

	mu       sync.Mutex // guards what follows, and changes to files in cfg.Dir
	copies   map[string]*workingCopy
	renamed  map[string]string // old ID → newer ID; see Resolve
	original map[string]string // current ID → first ID; see OriginalID
	changes  int               // changes made so far to any file
}

// workingCopy is the local version of one file.
type workingCopy struct {
	id      string     // current ID of the file; changes when OneDrive gives it one
	item    state.Item // as it was when the copy was made
	base    string     // cTag of the version the content builds on
	writers int        // handles open for writing
	pending bool       // has changes OneDrive does not have
	dropped bool       // the file was deleted; only open handles use it
	changes int        // identifies its latest change; see countChange
	sending bool       // an upload is under way

	// Uploads in a row that arrived different; see Uploader.arrived.
	damaged     int
	damagedHash string // of what OneDrive had after the last one
}

// DefaultDir returns the folder for working copies next to the state database
// at statePath. They are not in the cache folder because they may be the only
// copy of the user's changes, and a cache can be deleted at any time.
func DefaultDir(statePath string) string {
	return filepath.Join(filepath.Dir(statePath), "edits")
}

// Open prepares cfg.Dir and picks up the changes an earlier run did not
// upload. The caller must call Close. If another process has cfg.Dir open,
// the error is ErrInUse.
func Open(ctx context.Context, cfg Config) (_ *Edits, err error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	e := &Edits{
		cfg:      cfg,
		run:      rand.Text(),
		copies:   make(map[string]*workingCopy),
		renamed:  make(map[string]string),
		original: make(map[string]string),
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating edits directory: %w", err)
	}
	if e.lock, err = lockDir(cfg.Dir); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = e.Close() // report the real error
		}
	}()

	pending, err := cfg.State.AllPending(ctx)
	if err != nil {
		return nil, err
	}
	keep := make(map[string]bool)
	for _, p := range pending {
		if _, err := os.Stat(e.path(p.ItemID)); errors.Is(err, fs.ErrNotExist) {
			cfg.Logger.Error("a local change is gone: its file was deleted", "id", p.ItemID)
			if _, err := cfg.State.ClearPending(ctx, p.ItemID, p.Revision); err != nil {
				return nil, err
			}
			continue
		} else if err != nil {
			return nil, err
		}
		item, err := cfg.State.Item(ctx, p.ItemID)
		if err != nil {
			return nil, fmt.Errorf("resuming the upload of %s: %w", p.ItemID, err)
		}
		e.copies[p.ItemID] = &workingCopy{id: p.ItemID, item: item, base: p.BaseCTag, pending: true}
		keep[filepath.Base(e.path(p.ItemID))] = true
	}
	if err := e.cleanUp(keep); err != nil {
		return nil, fmt.Errorf("cleaning up edits: %w", err)
	}
	return e, nil
}

// Dir returns the folder that holds the working copies.
func (e *Edits) Dir() string { return e.cfg.Dir }

// Close lets other processes use the folder. Working copies stay on disk.
func (e *Edits) Close() error {
	return e.lock.Close()
}

// lockDir takes an exclusive lock on dir, held until the returned file is
// closed. The kernel also releases it if the process dies.
func lockDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrInUse
		}
		return nil, fmt.Errorf("locking %s: %w", dir, err)
	}
	return f, nil
}

// cleanUp removes half-made copies and sets aside those with no record of
// changes. The latter are normally files that were open but never written, but
// if the state database was lost they are the user's work, so they are kept.
func (e *Edits) cleanUp(keep map[string]bool) error {
	entries, err := os.ReadDir(e.cfg.Dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if keep[name] || name == lockName || !entry.Type().IsRegular() || strings.HasPrefix(name, recoveredPrefix) {
			continue
		}
		path := filepath.Join(e.cfg.Dir, name)
		if strings.HasPrefix(name, tempPrefix) {
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		aside := filepath.Join(e.cfg.Dir, recoveredPrefix+e.cfg.Now().Format("20060102-150405")+"-"+name)
		if err := os.Rename(path, aside); err != nil {
			return err
		}
		e.cfg.Logger.Warn("found a local file with no record of what it is; it was set aside", "path", aside)
	}
	return nil
}

// Item returns what is known about the item: the state's record, with the size
// and date of its working copy if it has one.
//
// Both are read under one lock. In two steps, an upload that finished in
// between would leave a new file with the size it was created with: zero.
func (e *Edits) Item(ctx context.Context, id string) (state.Item, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	id = e.resolve(id)
	item, err := e.cfg.State.Item(ctx, id)
	if err != nil || e.copies[id] == nil {
		return item, err
	}
	info, err := os.Stat(e.path(id))
	if err != nil {
		return state.Item{}, err
	}
	item.Size, item.ModTime = info.Size(), info.ModTime()
	return item, nil
}

// OpenRead opens the item's working copy for reading. It returns nil if there
// is none, and the cached content should be used.
func (e *Edits) OpenRead(id string) (*os.File, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	id = e.resolve(id)
	if e.copies[id] == nil {
		return nil, nil
	}
	return os.Open(e.path(id))
}

// SetModTime changes the modification time of the item's working copy, if it
// has one.
func (e *Edits) SetModTime(id string, t time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	id = e.resolve(id)
	if e.copies[id] == nil {
		return nil
	}
	return os.Chtimes(e.path(id), t, t)
}

// maxOpenAttempts limits how often opening a file starts over because its
// version changed meanwhile.
const maxOpenAttempts = 10

// errVersionChanged means the file got a new version while it was being
// opened.
var errVersionChanged = errors.New("the file changed while it was being opened")

// OpenWrite opens the item's working copy for reading and writing, making it
// from the cached content if there is none. The caller must close the handle.
func (e *Edits) OpenWrite(ctx context.Context, id string) (h *Handle, err error) {
	for range maxOpenAttempts {
		if h, err := e.openExisting(id); h != nil || err != nil {
			return h, err
		}
		h, err = e.openFromCache(ctx, id)
		// An upload or a refresh that ends right now replaces the cached
		// version we were about to copy. The next attempt sees the new one.
		if !errors.Is(err, errVersionChanged) && !errors.Is(err, fs.ErrNotExist) {
			return h, err
		}
	}
	return nil, err
}

// openFromCache makes a working copy from the item's cached content and opens
// it.
func (e *Edits) openFromCache(ctx context.Context, id string) (*Handle, error) {
	item, err := e.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	id = item.ID // the current one
	if item.Size > graph.MaxFileSize {
		return nil, graph.ErrTooLarge
	}
	// Downloading and copying can be slow, so they happen without the lock.
	cached, err := e.cfg.Cache.Get(ctx, id, item.CTag)
	if err != nil {
		return nil, err
	}
	tmp, err := e.copyToTemp(cached, item.ModTime)
	if err != nil {
		return nil, fmt.Errorf("making a working copy: %w", err)
	}
	defer func() { _ = os.Remove(tmp) }() // already renamed if it was used

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.copies[id] == nil { // else another program got here first: use its copy
		current, err := e.cfg.State.Item(ctx, id)
		if err != nil {
			return nil, err
		}
		if current.CTag != item.CTag {
			return nil, errVersionChanged
		}
		if err := os.Rename(tmp, e.path(id)); err != nil {
			return nil, err
		}
		e.copies[id] = &workingCopy{id: id, item: item, base: item.CTag}
	}
	return e.openLocked(id)
}

func (e *Edits) openExisting(id string) (*Handle, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	id = e.resolve(id)
	if e.copies[id] == nil {
		return nil, nil
	}
	return e.openLocked(id)
}

// openLocked opens an existing working copy. e.mu must be held.
func (e *Edits) openLocked(id string) (*Handle, error) {
	f, err := os.OpenFile(e.path(id), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	wc := e.copies[id]
	wc.writers++
	return &Handle{edits: e, wc: wc, file: f}, nil
}

// copyToTemp copies src to a temporary file in the edits folder, dated
// modTime, and returns its path.
func (e *Edits) copyToTemp(src string, modTime time.Time) (_ string, err error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }() // only read from
	out, err := os.CreateTemp(e.cfg.Dir, tempPrefix+"*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(out.Name()) // best effort; report the real error
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(out.Name(), modTime, modTime); err != nil {
			return "", err
		}
	}
	return out.Name(), nil
}

// markChanged records that the working copy has changes to upload.
func (e *Edits) markChanged(wc *workingCopy) error {
	// Not tied to the request that wrote: once the data is on disk, the
	// record must be too, even if the program was stopped.
	ctx := context.Background()

	e.mu.Lock()
	defer e.mu.Unlock()
	if wc.dropped {
		return nil
	}
	err := e.cfg.State.InTx(ctx, func(tx *state.Store) error {
		// The item may have been deleted on OneDrive while the file was open.
		if _, err := tx.Item(ctx, wc.id); errors.Is(err, state.ErrNotFound) {
			if err := tx.PutItem(ctx, wc.item); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		return tx.MarkPending(ctx, wc.id, wc.base, e.cfg.Now())
	})
	if err != nil {
		return err
	}
	wc.pending = true
	e.countChange(wc)
	return nil
}

// countChange gives the working copy's latest change a number no other change
// has had, so that an upload can tell whether its content is still current.
// e.mu must be held.
func (e *Edits) countChange(wc *workingCopy) {
	e.changes++
	wc.changes = e.changes
}

// release drops one writer, and the working copy if nothing needs it.
func (e *Edits) release(wc *workingCopy) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if wc.writers == 0 {
		return nil // Unmounted did it already
	}
	wc.writers--
	if wc.writers > 0 || wc.pending || wc.dropped {
		return nil
	}
	delete(e.copies, wc.id)
	return os.Remove(e.path(wc.id))
}

// Unmounted says that no program can have a file open any more. When a file is
// closed just before unmounting, the kernel may not say so, and what was saved
// would wait for the next run to be uploaded.
func (e *Edits) Unmounted() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, wc := range e.copies {
		wc.writers = 0
	}
}

// path returns where the item's working copy lives. Hashing the ID makes it a
// safe file name.
func (e *Edits) path(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(e.cfg.Dir, hex.EncodeToString(sum[:]))
}

// Handle is a working copy open for reading and writing. It is safe for
// concurrent use.
type Handle struct {
	file  *os.File
	edits *Edits
	wc    *workingCopy

	mu     sync.Mutex
	marked bool // a change was recorded since the last Flush
}

// ReadAt reads into p from offset off.
func (h *Handle) ReadAt(p []byte, off int64) (int, error) {
	return h.file.ReadAt(p, off)
}

// Sync makes sure what was written so far is on disk.
func (h *Handle) Sync() error {
	return h.file.Sync()
}

// WriteAt writes p at offset off.
func (h *Handle) WriteAt(p []byte, off int64) (int, error) {
	if off+int64(len(p)) > graph.MaxFileSize {
		return 0, graph.ErrTooLarge
	}
	if err := h.beforeChange(); err != nil {
		return 0, err
	}
	return h.file.WriteAt(p, off)
}

// Truncate changes the size of the file.
func (h *Handle) Truncate(size int64) error {
	if size > graph.MaxFileSize {
		return graph.ErrTooLarge
	}
	if err := h.beforeChange(); err != nil {
		return err
	}
	return h.file.Truncate(size)
}

// beforeChange records the change before it is made: after a crash, a file
// marked without need is uploaded again, but an unmarked one would be lost.
func (h *Handle) beforeChange() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.marked {
		return nil
	}
	if err := h.edits.markChanged(h.wc); err != nil {
		return err
	}
	h.marked = true
	return nil
}

// Flush restarts the wait before the upload if the file changed since the
// last Flush.
func (h *Handle) Flush() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.marked {
		return nil
	}
	if err := h.edits.markChanged(h.wc); err != nil {
		return err
	}
	h.marked = false
	return nil
}

// Close flushes and closes the file.
func (h *Handle) Close() error {
	return errors.Join(h.Flush(), h.file.Close(), h.edits.release(h.wc))
}
