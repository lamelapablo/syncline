package fusefs

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"

	"github.com/lamelapablo/syncline/internal/edits"
)

// Compile-time checks, as in fusefs.go.
var (
	_ fs.NodeSetattrer = (*node)(nil)
	_ fs.NodeCreater   = (*node)(nil)
	_ fs.NodeMkdirer   = (*node)(nil)
	_ fs.NodeRenamer   = (*node)(nil)
	_ fs.NodeUnlinker  = (*node)(nil)
	_ fs.NodeRmdirer   = (*node)(nil)
	_ fs.NodeStatfser  = (*node)(nil)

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

// Create makes a new file and opens it.
func (n *node) Create(ctx context.Context, name string, flags, _ uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if n.fsys.Edits == nil {
		return nil, nil, 0, syscall.EROFS
	}
	h, it, err := n.fsys.Edits.Create(ctx, n.itemID(), name)
	if errors.Is(err, edits.ErrExists) && flags&syscall.O_EXCL == 0 {
		// It appeared after the kernel looked: open it, as open(2) would.
		if it, err = n.fsys.State.Child(ctx, n.itemID(), name); err == nil {
			h, err = n.fsys.Edits.OpenWrite(ctx, it.ID)
		}
		if err == nil && flags&syscall.O_TRUNC != 0 {
			err = h.Truncate(0)
		}
	}
	if err != nil {
		return nil, nil, 0, n.fail("creating "+name, err)
	}
	inode := n.child(ctx, it, out)
	return inode, &writeHandle{n: inode.Operations().(*node), h: h}, 0, fs.OK
}

// Mkdir creates a folder.
func (n *node) Mkdir(ctx context.Context, name string, _ uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.fsys.Edits == nil {
		return nil, syscall.EROFS
	}
	it, err := n.fsys.Edits.CreateFolder(ctx, n.itemID(), name)
	if err != nil {
		return nil, n.fail("creating folder "+name, err)
	}
	return n.child(ctx, it, out), fs.OK
}

// Rename moves an entry of this folder to another folder, another name, or
// both.
func (n *node) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if n.fsys.Edits == nil {
		return syscall.EROFS
	}
	if flags&^unix.RENAME_NOREPLACE != 0 {
		return syscall.EINVAL // swapping two files is not supported
	}
	it, err := n.fsys.State.Child(ctx, n.itemID(), name)
	if err == nil {
		replace := flags&unix.RENAME_NOREPLACE == 0
		err = n.fsys.Edits.Rename(ctx, it.ID, newParent.(*node).itemID(), newName, replace)
	}
	if err != nil {
		return n.fail("renaming "+name, err)
	}
	return fs.OK
}

// Unlink deletes a file.
func (n *node) Unlink(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, (*edits.Edits).Remove)
}

// Rmdir deletes an empty folder.
func (n *node) Rmdir(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, (*edits.Edits).RemoveFolder)
}

// remove deletes the entry called name with the given method of Edits.
func (n *node) remove(ctx context.Context, name string, method func(*edits.Edits, context.Context, string) error) syscall.Errno {
	if n.fsys.Edits == nil {
		return syscall.EROFS
	}
	it, err := n.fsys.State.Child(ctx, n.itemID(), name)
	if err == nil {
		err = method(n.fsys.Edits, ctx, it.ID)
	}
	if err != nil {
		return n.fail("deleting "+name, err)
	}
	return fs.OK
}

// Statfs reports the space of the local disk that holds the changes: file
// managers refuse to copy to a filesystem that seems full.
func (n *node) Statfs(_ context.Context, out *fuse.StatfsOut) syscall.Errno {
	if n.fsys.Edits == nil {
		return fs.OK
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(n.fsys.Edits.Dir(), &st); err != nil {
		return n.fail("statfs", err)
	}
	out.FromStatfsT(&st)
	return fs.OK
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
