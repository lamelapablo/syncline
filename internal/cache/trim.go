package cache

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Used returns how many bytes the cache takes up.
func (c *Cache) Used() (int64, error) {
	entries, err := c.scan()
	return totalSize(entries), err
}

// Trim deletes contents until the cache takes up at most limit bytes: first
// what belongs to none of ids, the items that exist, and then what was used
// longest ago. It returns how many bytes that freed. The items in keep are left
// alone and do not count.
//
// The content used last always stays. If it alone is over the limit, deleting
// it would mean downloading it again and again while it is being used.
func (c *Cache) Trim(limit int64, ids []string, keep map[string]bool) (freed int64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock() // no download can start meanwhile
	entries, err := c.scan()
	if err != nil {
		return 0, err
	}
	// Folders are named after a hash, which cannot be undone.
	byDir := make(map[string]string, len(ids))
	for _, id := range ids {
		byDir[hash(id)] = id
	}
	entries = slices.DeleteFunc(entries, func(e entry) bool { return keep[byDir[e.dir]] })
	used := totalSize(entries)
	if used <= limit {
		return 0, nil
	}
	downloading := make(map[string]bool)
	for _, d := range c.inflight {
		downloading[hash(d.id)] = true
	}
	entries = slices.DeleteFunc(entries, func(e entry) bool { return downloading[e.dir] })
	leftover := func(e entry) bool { return byDir[e.dir] == "" || e.temp }
	slices.SortFunc(entries, func(a, b entry) int {
		if leftover(a) != leftover(b) {
			if leftover(a) {
				return -1
			}
			return 1
		}
		return a.lastUse.Compare(b.lastUse)
	})

	var errs []error
	for i, e := range entries {
		if used <= limit || i == len(entries)-1 && !leftover(e) {
			break
		}
		if err := os.Remove(filepath.Join(c.Dir, e.dir, e.name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		_ = os.Remove(filepath.Join(c.Dir, e.dir)) // fails if it is not empty
		used -= e.size
		freed += e.size
		if !leftover(e) {
			c.markChanged(byDir[e.dir])
		}
	}
	return freed, errors.Join(errs...)
}

// entry is a file in the cache.
type entry struct {
	dir, name string
	size      int64
	lastUse   time.Time
	temp      bool // a download that did not finish, or is under way
}

func (c *Cache) scan() ([]entry, error) {
	var entries []entry
	err := filepath.WalkDir(c.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return ignoreMissing(err)
		}
		info, err := d.Info()
		if err != nil {
			return ignoreMissing(err)
		}
		entries = append(entries, entry{
			dir:     filepath.Base(filepath.Dir(path)),
			name:    d.Name(),
			size:    info.Size(),
			lastUse: lastUse(info),
			temp:    strings.HasPrefix(d.Name(), tempPrefix),
		})
		return nil
	})
	return entries, err
}

// ignoreMissing drops the error of a file that was deleted during the scan.
func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func totalSize(entries []entry) int64 {
	var size int64
	for _, e := range entries {
		size += e.size
	}
	return size
}

// touch records that the content at path is being used. Linux does not do it
// on every read (see "relatime" in mount(8)), so the cache sets the access time
// itself. Failing is not serious: the content only looks older than it is.
func (c *Cache) touch(path string) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	_ = os.Chtimes(path, now(), time.Time{}) // the zero time leaves the other date alone
}

func lastUse(info fs.FileInfo) time.Time {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Atim.Unix())
	}
	return info.ModTime()
}
