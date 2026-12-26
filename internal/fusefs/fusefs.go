// Package fusefs is the FUSE filesystem that shows OneDrive in a local
// folder. Listings and attributes come from the state database, so they
// never wait for the network; a file's content is fetched only when the file
// is opened. Files can be changed if FS.Edits is set.
package fusefs

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"os"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// Contents provides the local path of a file's content, fetching it if
// needed. *cache.Cache implements it.
type Contents interface {
	Get(ctx context.Context, id, ctag string) (string, error)
}

// FS holds what every node of the filesystem needs.
type FS struct {
	State    *state.Store
	Contents Contents
	Edits    *edits.Edits // nil makes the mount read-only
	Logger   *slog.Logger // nil discards log messages
}

// cacheTimeout is how long the kernel may reuse names and attributes before
// asking again. Short, because the metadata changes in the background.
const cacheTimeout = time.Second

// Mount mounts the filesystem on dir and starts serving it. The caller must
// eventually call Unmount on the returned server.
func Mount(ctx context.Context, dir string, fsys *FS) (*fuse.Server, error) {
	rootID, err := fsys.State.RootID(ctx)
	if errors.Is(err, state.ErrNotFound) {
		return nil, errors.New("the drive has not been read yet")
	}
	if err != nil {
		return nil, err
	}

	var options []string
	if fsys.Edits == nil {
		options = append(options, "ro")
	}
	timeout := cacheTimeout
	root := &node{fsys: fsys, id: rootID}
	server, err := fs.Mount(dir, root, &fs.Options{
		MountOptions: fuse.MountOptions{
			FsName:  "syncline",
			Name:    "syncline",
			Options: options,
		},
		EntryTimeout:    &timeout,
		AttrTimeout:     &timeout,
		NegativeTimeout: &timeout,
		UID:             uint32(os.Getuid()),
		GID:             uint32(os.Getgid()),
	})
	if err != nil {
		return nil, fmt.Errorf("mounting on %s: %w", dir, err)
	}
	return server, nil
}

// node is one file or folder. It stores only the OneDrive ID and reads
// everything else from the state when asked, so it always reflects the
// latest metadata.
type node struct {
	fs.Inode
	fsys *FS
	id   string
}

// Compile-time checks that node implements the operations we rely on.
var (
	_ fs.NodeLookuper  = (*node)(nil)
	_ fs.NodeReaddirer = (*node)(nil)
	_ fs.NodeGetattrer = (*node)(nil)
	_ fs.NodeOpener    = (*node)(nil)
)

// Lookup finds the entry called name in this folder.
func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	it, err := n.fsys.State.Child(ctx, n.itemID(), name)
	if errors.Is(err, state.ErrNotFound) {
		return nil, syscall.ENOENT
	}
	if err != nil {
		return nil, n.fail("lookup", err)
	}
	return n.child(ctx, it, out), fs.OK
}

// child returns the inode for it, an entry of this folder, and describes it
// in out.
func (n *node) child(ctx context.Context, it state.Item, out *fuse.EntryOut) *fs.Inode {
	n.fsys.fillAttr(ctx, it, &out.Attr)
	child := &node{fsys: n.fsys, id: it.ID}
	return n.NewInode(ctx, child, fs.StableAttr{Mode: fileType(it), Ino: n.fsys.inode(it.ID)})
}

// itemID returns the item's current ID, which changes when OneDrive receives
// a new file.
func (n *node) itemID() string {
	if n.fsys.Edits == nil {
		return n.id
	}
	return n.fsys.Edits.Resolve(n.id)
}

// item returns the item's current metadata.
func (n *node) item(ctx context.Context) (state.Item, error) {
	if n.fsys.Edits == nil {
		return n.fsys.State.Item(ctx, n.id)
	}
	return n.fsys.Edits.Item(ctx, n.id)
}

// Readdir lists this folder.
func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	items, err := n.fsys.State.Children(ctx, n.itemID())
	if err != nil {
		return nil, n.fail("readdir", err)
	}
	entries := make([]fuse.DirEntry, len(items))
	for i, it := range items {
		entries[i] = fuse.DirEntry{Name: it.Name, Mode: fileType(it), Ino: n.fsys.inode(it.ID)}
	}
	return fs.NewListDirStream(entries), fs.OK
}

// Getattr reports size, dates and permissions.
func (n *node) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	it, err := n.item(ctx)
	if errors.Is(err, state.ErrNotFound) {
		return syscall.ENOENT // deleted on OneDrive since the kernel looked it up
	}
	if err != nil {
		return n.fail("getattr", err)
	}
	n.fsys.fillAttr(ctx, it, &out.Attr)
	return fs.OK
}

// Open opens the file's working copy if it is being written or has changes
// not uploaded yet. Otherwise it fetches the content into the cache and opens
// the cached copy, and reads go straight to that local file.
func (n *node) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if flags&(syscall.O_WRONLY|syscall.O_RDWR) != 0 {
		h, errno := n.openWrite(ctx)
		if errno != fs.OK {
			return nil, 0, errno
		}
		return &writeHandle{n: n, h: h}, 0, fs.OK
	}
	fh, err := n.openRead(ctx)
	// An upload or a refresh that ends right now replaces the cached version
	// we were about to open. Trying again finds the new one.
	for attempt := 1; errors.Is(err, os.ErrNotExist) && attempt < maxOpenAttempts; attempt++ {
		fh, err = n.openRead(ctx)
	}
	if err != nil {
		return nil, 0, n.fail("open", err)
	}
	return fh, 0, fs.OK
}

// maxOpenAttempts limits how often opening a file starts over.
const maxOpenAttempts = 10

// openRead opens the working copy, or else the cached content.
func (n *node) openRead(ctx context.Context) (fs.FileHandle, error) {
	if n.fsys.Edits != nil {
		f, err := n.fsys.Edits.OpenRead(n.id)
		if err != nil {
			return nil, fmt.Errorf("opening working copy: %w", err)
		}
		if f != nil {
			return &readHandle{f}, nil
		}
	}
	it, err := n.item(ctx)
	if err != nil {
		return nil, err
	}
	path, err := n.fsys.Contents.Get(ctx, it.ID, it.CTag)
	if err != nil {
		return nil, fmt.Errorf("fetching %s: %w", it.Name, err)
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening cached %s: %w", it.Name, err)
	}
	return fs.NewLoopbackFile(fd), nil
}

// errnos are the numbers for the errors a program can do something about.
var errnos = []struct {
	err   error
	errno syscall.Errno
}{
	{state.ErrNotFound, syscall.ENOENT},
	{graph.ErrTooLarge, syscall.EFBIG},
	{edits.ErrExists, syscall.EEXIST},
	{edits.ErrNotEmpty, syscall.ENOTEMPTY},
	{edits.ErrInvalidName, syscall.EINVAL},
	{edits.ErrChanged, syscall.EBUSY},
}

// fail turns err into the error number returned to the program. A request
// the kernel interrupted (the program was stopped, or gave up waiting)
// becomes EINTR, and refusals have their own numbers. Neither is logged:
// nothing went wrong here. Anything else is logged and becomes EIO, the generic "input/output error".
func (n *node) fail(op string, err error) syscall.Errno {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return syscall.EINTR
	}
	if errors.Is(err, syscall.ENOSPC) {
		return syscall.ENOSPC // the local disk is full; the program should say so
	}
	for _, known := range errnos {
		if errors.Is(err, known.err) {
			return known.errno
		}
	}
	n.fsys.logger().Error("filesystem operation failed", "op", op, "id", n.id, "err", err)
	return syscall.EIO
}

func (f *FS) logger() *slog.Logger {
	if f.Logger != nil {
		return f.Logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fillAttr describes it, or its latest version if it changed meanwhile. A working copy's size and date win over OneDrive's.
func (f *FS) fillAttr(ctx context.Context, it state.Item, out *fuse.Attr) {
	if f.Edits != nil {
		if current, err := f.Edits.Item(ctx, it.ID); err == nil {
			it = current
		} // else it was deleted a moment ago: describe what it was
	}
	out.Mode = fileType(it) | 0o644
	if it.IsFolder {
		out.Mode = fileType(it) | 0o755
	}
	out.Size = uint64(it.Size)
	out.Blocks = (out.Size + 511) / 512 // what du and Dolphin's "size on disk" count
	out.Nlink = 1
	if !it.ModTime.IsZero() {
		out.SetTimes(&it.ModTime, &it.ModTime, &it.ModTime)
	}
}

func fileType(it state.Item) uint32 {
	if it.IsFolder {
		return fuse.S_IFDIR
	}
	return fuse.S_IFREG
}

// inode returns the inode number of the item, which stays the same when a new
// file gets its ID from OneDrive.
func (f *FS) inode(id string) uint64 {
	if f.Edits != nil {
		id = f.Edits.OriginalID(id)
	}
	return inode(id)
}

// inode derives a stable inode number from a OneDrive ID, so the kernel and
// programs see the same number for the same item across lookups and mounts.
func inode(id string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id)) // writing to a hash never fails
	return h.Sum64()
}
