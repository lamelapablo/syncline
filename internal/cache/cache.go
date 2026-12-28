// Package cache keeps downloaded file contents on disk, one version per
// file, so a file opened twice is downloaded once.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
)

// Downloader fetches a file's content. If what arrives is not what it should be,
// the error wraps a *graph.DamagedError. *graph.Client implements it.
type Downloader interface {
	Download(ctx context.Context, id string, w io.Writer) (int64, error)
}

// tempPrefix starts the name of contents still being downloaded.
const tempPrefix = ".tmp-"

// Cache stores contents under Dir, as Dir/<hash of item ID>/<hash of cTag>.
// Hashing makes any ID or cTag a safe file name, and keeping one directory
// per item makes it easy to drop every version of it.
//
// A Cache is safe for concurrent use.
type Cache struct {
	Dir    string
	Remote Downloader
	Now    func() time.Time // time.Now if nil

	mu       sync.Mutex
	inflight map[string]*download // by content path
	changed  map[string]bool      // IDs of items; see TakeChanged
}

// download is a download in progress that other callers can wait for.
type download struct {
	id       string
	received atomic.Int64  // bytes so far
	done     chan struct{} // closed when the download finishes
	err      error         // valid once done is closed
}

// Write counts the bytes of p. It lets io.MultiWriter report the progress.
func (d *download) Write(p []byte) (int, error) {
	d.received.Add(int64(len(p)))
	return len(p), nil
}

// Download describes a download in progress.
type Download struct {
	ID       string // of the item
	Received int64  // bytes so far
}

// Downloads returns the downloads in progress, in no particular order.
func (c *Cache) Downloads() []Download {
	c.mu.Lock()
	defer c.mu.Unlock()
	var all []Download
	for _, d := range c.inflight {
		all = append(all, Download{ID: d.id, Received: d.received.Load()})
	}
	return all
}

// New returns a Cache that stores contents in dir and fetches them with
// remote.
func New(dir string, remote Downloader) *Cache {
	return &Cache{Dir: dir, Remote: remote, inflight: make(map[string]*download)}
}

// DefaultDir returns $XDG_CACHE_HOME/syncline, usually ~/.cache/syncline.
func DefaultDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("finding cache directory: %w", err)
	}
	return filepath.Join(dir, "syncline"), nil
}

// FreeSpace returns how many bytes are free on the disk of the cache.
func (c *Cache) FreeSpace() (int64, error) {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return 0, err
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(c.Dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * st.Bsize, nil
}

// Has reports whether the given version of the item is cached.
func (c *Cache) Has(id, ctag string) bool {
	_, err := os.Stat(c.contentPath(id, ctag))
	return err == nil
}

// Get returns the path of the cached content of the item's version ctag,
// downloading it first if needed. Concurrent calls for the same version
// share one download. Older cached versions of the item are removed.
func (c *Cache) Get(ctx context.Context, id, ctag string) (string, error) {
	path := c.contentPath(id, ctag)
	if _, err := os.Stat(path); err == nil {
		c.touch(path)
		return path, nil
	}

	dl, first := c.join(id, path)
	if first {
		// Download, then tell everyone waiting.
		dl.err = c.fetch(ctx, dl, path)
		c.mu.Lock()
		delete(c.inflight, path)
		if dl.err == nil {
			c.touch(path)
			c.markChanged(id)
		}
		c.mu.Unlock()
		close(dl.done)
	}

	select {
	case <-dl.done:
		if dl.err != nil {
			return "", dl.err
		}
		return path, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// join returns the download of path to wait for. If first is true there was none,
// and the caller must do it.
func (c *Cache) join(id, path string) (dl *download, first bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if dl, running := c.inflight[path]; running {
		return dl, false
	}
	dl = &download{id: id, done: make(chan struct{})}
	// Another caller may have finished since this one looked for the file.
	if _, err := os.Stat(path); err == nil {
		close(dl.done)
		return dl, false
	}
	c.inflight[path] = dl
	return dl, true
}

// Remove drops every cached version of the item.
func (c *Cache) Remove(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := os.Stat(c.itemDir(id)); err == nil {
		c.markChanged(id)
	}
	return os.RemoveAll(c.itemDir(id))
}

// TakeChanged returns the IDs of the items whose content was added or removed
// since the last call.
func (c *Cache) TakeChanged() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := slices.Collect(maps.Keys(c.changed))
	c.changed = nil
	return ids
}

// markChanged records a change for TakeChanged. c.mu must be held.
func (c *Cache) markChanged(id string) {
	if c.changed == nil {
		c.changed = make(map[string]bool)
	}
	c.changed[id] = true
}

// ErrDownloading means the item was left alone because it is being downloaded.
var ErrDownloading = errors.New("the file is being downloaded")

// Free drops every cached version of the item, unless it is being downloaded,
// and returns how many bytes they took up.
func (c *Cache) Free(id string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock() // no download can start meanwhile
	for _, d := range c.inflight {
		if d.id == id {
			return 0, ErrDownloading
		}
	}
	entries, err := os.ReadDir(c.itemDir(id))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	c.markChanged(id)
	var size int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil { // else it is gone already
			size += info.Size()
		}
	}
	return size, os.RemoveAll(c.itemDir(id))
}

// Adopt moves the file at src into the cache as the content of the item's
// version ctag, replacing older versions. It saves downloading what was just
// uploaded. src must be on the same filesystem as the cache.
func (c *Cache) Adopt(id, ctag, src string) error {
	path := c.contentPath(id, ctag)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Rename(src, path); err != nil {
		return err
	}
	c.touch(path)
	c.mu.Lock()
	c.markChanged(id)
	c.mu.Unlock()
	return removeOthers(dir, filepath.Base(path))
}

// fetch downloads the item of dl to a temporary file and renames it to path, then
// removes the item's other versions.
func (c *Cache) fetch(ctx context.Context, dl *download, path string) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name()) // best-effort cleanup; report the real error
		}
	}()

	if err := c.download(ctx, dl, tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return removeOthers(dir, filepath.Base(path))
}

// maxDownloads is how often content that arrives damaged is downloaded.
const maxDownloads = 3

// download writes the content of dl's item to f. If it arrives damaged, it is
// downloaded again.
//
// If the same content arrives twice, it is accepted. The way here did not damage
// it: OneDrive describes some files wrongly, such as photos and documents that it
// changed itself, and nobody could open them otherwise.
func (c *Cache) download(ctx context.Context, dl *download, f *os.File) error {
	last := "" // the hash of what arrived before
	for attempt := 1; ; attempt++ {
		_, err := c.Remote.Download(ctx, dl.id, io.MultiWriter(f, dl))
		var damaged *graph.DamagedError
		if !errors.As(err, &damaged) {
			return err // nil if all went well
		}
		if damaged.Got == last {
			return nil
		}
		if attempt == maxDownloads {
			return err
		}
		last = damaged.Got

		dl.received.Store(0)
		if err := f.Truncate(0); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
}

// removeOthers deletes every finished file in dir except keep. Temporary
// files are left alone: they may belong to a download still running.
func removeOthers(dir, keep string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		if name == keep || strings.HasPrefix(name, tempPrefix) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Cache) itemDir(id string) string {
	return filepath.Join(c.Dir, hash(id))
}

func (c *Cache) contentPath(id, ctag string) string {
	return filepath.Join(c.itemDir(id), hash(ctag))
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16]) // 128 bits is plenty to avoid clashes
}
