package fusefs

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/state"
)

// Compile-time checks, as in fusefs.go.
var (
	_ fs.NodeSetattrer = (*node)(nil)
	_ fs.NodeCreater   = (*node)(nil)
	_ fs.NodeMkdirer   = (*node)(nil)
	_ fs.NodeRenamer   = (*node)(nil)
	_ fs.NodeUnlinker  = (*node)(nil)
	_ fs.NodeRmdirer   = (*node)(nil)

	_ fs.FileReader   = (*writeHandle)(nil)
	_ fs.FileWriter   = (*writeHandle)(nil)
	_ fs.FileFlusher  = (*writeHandle)(nil)
	_ fs.FileFsyncer  = (*writeHandle)(nil)
	_ fs.FileReleaser = (*writeHandle)(nil)
	_ fs.FileReader   = (*readHandle)(nil)
	_ fs.FileReleaser = (*readHandle)(nil)
)

// openWrite opens the file's working copy, making it if needed.
func (n *node) openWrite(ctx context.Context) (*edits.Handle, syscall.Errno) {
	if n.fsys.Edits == nil {
		return nil, syscall.EROFS
	}
	h, err := n.fsys.Edits.OpenWrite(ctx, n.id)
	if errors.Is(err, state.ErrNotFound) {
		return nil, syscall.ENOENT
	}
	if err != nil {
		return nil, n.fail("opening for writing", err)
	}
	return h, fs.OK
}

// Setattr changes the size or the modification time. Permissions and owners
// do not exist on OneDrive; changes to them are ignored rather than refused,
// because many programs set them after saving and would report an error.
func (n *node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if n.fsys.Edits == nil {
		return syscall.EROFS
	}
	if size, ok := in.GetSize(); ok {
		if errno := n.truncate(ctx, f, int64(size)); errno != fs.OK {
			return errno
		}
	}
	if t, ok := in.GetMTime(); ok {
		if err := n.fsys.Edits.SetModTime(n.id, t); err != nil {
			return n.fail("setting the date", err)
		}
	}
	return n.Getattr(ctx, f, out)
}

// truncate uses the open handle f if there is one, or a temporary one.
func (n *node) truncate(ctx context.Context, f fs.FileHandle, size int64) syscall.Errno {
	if wh, ok := f.(*writeHandle); ok {
		if err := wh.h.Truncate(size); err != nil {
			return n.fail("truncate", err)
		}
		return fs.OK
	}
	h, errno := n.openWrite(ctx)
	if errno != fs.OK {
		return errno
	}
	if err := errors.Join(h.Truncate(size), h.Close()); err != nil {
		return n.fail("truncate", err)
	}
	return fs.OK
}

// The operations below are not supported yet. They are refused explicitly
// because go-fuse's default for some of them is to report success.

// Create refuses to create a file.
func (n *node) Create(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, syscall.EROFS
}

// Mkdir refuses to create a folder.
func (n *node) Mkdir(context.Context, string, uint32, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, syscall.EROFS
}

// Rename refuses to rename or move an entry.
func (n *node) Rename(context.Context, string, fs.InodeEmbedder, string, uint32) syscall.Errno {
	return syscall.EROFS
}

// Unlink refuses to delete a file.
func (n *node) Unlink(context.Context, string) syscall.Errno {
	return syscall.EROFS
}

// Rmdir refuses to delete a folder.
func (n *node) Rmdir(context.Context, string) syscall.Errno {
	return syscall.EROFS
}

// writeHandle is a file open for writing.
type writeHandle struct {
	n *node
	h *edits.Handle
}

func (w *writeHandle) Read(_ context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	read, err := w.h.ReadAt(dest, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, w.n.fail("read", err)
	}
	return fuse.ReadResultData(dest[:read]), fs.OK
}

func (w *writeHandle) Write(_ context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	written, err := w.h.WriteAt(data, off)
	if err != nil {
		return uint32(written), w.n.fail("write", err)
	}
	return uint32(written), fs.OK
}

// Flush runs every time a program closes the file.
func (w *writeHandle) Flush(context.Context) syscall.Errno {
	if err := w.h.Flush(); err != nil {
		return w.n.fail("flush", err)
	}
	return fs.OK
}

func (w *writeHandle) Fsync(context.Context, uint32) syscall.Errno {
	if err := w.h.Sync(); err != nil {
		return w.n.fail("fsync", err)
	}
	return fs.OK
}

// Release runs once, when no program has the file open any more.
func (w *writeHandle) Release(context.Context) syscall.Errno {
	if err := w.h.Close(); err != nil {
		return w.n.fail("close", err)
	}
	return fs.OK
}

// readHandle is a working copy open only for reading.
type readHandle struct {
	f *os.File
}

func (r *readHandle) Read(_ context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	read, err := r.f.ReadAt(dest, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fs.ToErrno(err)
	}
	return fuse.ReadResultData(dest[:read]), fs.OK
}

func (r *readHandle) Release(context.Context) syscall.Errno {
	return fs.ToErrno(r.f.Close())
}
