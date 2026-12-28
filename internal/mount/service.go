// Package mount runs Syncline's files-on-demand service: it brings the
// metadata up to date, mounts the filesystem, keeps refreshing in the
// background, uploads local changes and unmounts when told to stop.
package mount

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/fusefs"
	"github.com/lamelapablo/syncline/internal/meta"
	"github.com/lamelapablo/syncline/internal/state"
)

// ErrFolderNotEmpty means the mount point holds files. Mounting over them
// would hide them, so Syncline refuses.
var ErrFolderNotEmpty = errors.New("folder is not empty")

// DefaultInterval is how often the metadata is refreshed while mounted.
const DefaultInterval = time.Minute

// DefaultPushInterval is how often Syncline looks for local changes to upload.
const DefaultPushInterval = time.Second

// DefaultRetryInterval is how long it waits after an upload failed.
const DefaultRetryInterval = 30 * time.Second

// lastPushTimeout limits how long stopping can take because of uploads.
const lastPushTimeout = 30 * time.Second

// Service mounts OneDrive on Dir and keeps it current.
type Service struct {
	Dir       string
	State     *state.Store
	Refresher *meta.Refresher
	Cache     *cache.Cache
	Interval  time.Duration // DefaultInterval if zero

	// CacheLimit returns how many bytes downloaded files may take up, or 0 for
	// no limit. It is called often, so a new limit applies soon. May be nil.
	CacheLimit func() (int64, error)

	// FreeSpace returns how many bytes are free for downloads. If nil, it is
	// what the disk of the cache has.
	FreeSpace func() (int64, error)

	Uploader      *edits.Uploader // sends local changes; nil makes the mount read-only
	PushInterval  time.Duration   // DefaultPushInterval if zero
	RetryInterval time.Duration   // DefaultRetryInterval if zero

	Notifier Notifier // tells the user what happened; may be nil

	// OnFilesChanged, if set before OnReady returns, is called with the paths
	// of the folders in which files changed their state; see Files.
	OnFilesChanged func(folders []string)
	WatchInterval  time.Duration // DefaultWatchInterval if zero

	Logger  *slog.Logger // nil discards log messages
	OnReady func()       // called once the filesystem is mounted

	mounted atomic.Bool
	// Without a desktop everything fails, so only the first failure is logged.
	folderFailed, noticeFailed sync.Once
	trimFailed, keepFailed     sync.Once

	keepWake chan struct{}         // see wakeKeeper; nil unless Run is running
	keepMu   sync.Mutex            // guards what follows
	missing  map[string]state.Item // kept files still to be downloaded, by ID
	reported map[string]bool       // IDs of folders; see reportFolders
}

// Notifier passes on to the desktop what happened. *desktop.Notifier
// implements it.
type Notifier interface {
	// FolderChanged says that windows showing the folder must read it again.
	FolderChanged(ctx context.Context, path string) error
	// Conflict says that both versions of a file were kept.
	Conflict(ctx context.Context, name, savedAs string) error
}

// Run mounts the filesystem and serves it until ctx is canceled, then
// unmounts it. It returns early with an error if the folder cannot be
// used, if there is no metadata and it cannot be fetched, or if the
// filesystem is unmounted from outside.
func (s *Service) Run(ctx context.Context) error {
	if err := prepareDir(s.Dir); err != nil {
		return err
	}

	// Offline is fine if the drive was read before: the last known state is
	// shown, and cached files can still be opened.
	if err := s.refresh(ctx); err != nil {
		if _, rerr := s.State.RootID(ctx); rerr != nil {
			return fmt.Errorf("reading the drive: %w", err)
		}
		s.logger().Warn("could not refresh the drive; showing the last known state", "err", err)
	}

	fsys := &fusefs.FS{State: s.State, Contents: s.Cache, Logger: s.Logger}
	if s.Uploader != nil {
		fsys.Edits = s.Uploader.Edits
		s.Uploader.OnConflict = s.conflict
	}
	server, err := fusefs.Mount(ctx, s.Dir, fsys)
	if err != nil {
		return err
	}
	s.keepWake = make(chan struct{}, 1)
	s.mounted.Store(true)
	defer s.mounted.Store(false)
	if s.OnReady != nil {
		s.OnReady()
	}

	// Wait returns when the filesystem is unmounted, by us or from outside.
	unmounted := make(chan struct{})
	go func() {
		server.Wait()
		close(unmounted)
	}()

	ticker := time.NewTicker(orDefault(s.Interval, DefaultInterval))
	defer ticker.Stop()

	if s.OnFilesChanged != nil {
		var watching sync.WaitGroup
		watchCtx, stopWatching := context.WithCancel(ctx)
		watching.Go(func() { s.watchFiles(watchCtx) })
		defer watching.Wait()
		defer stopWatching()
	}

	var keeping sync.WaitGroup
	keepCtx, stopKeeping := context.WithCancel(ctx)
	keeping.Go(func() { s.keepLoop(keepCtx) })
	defer keeping.Wait()
	defer stopKeeping()
	s.wakeKeeper()

	stopUploads := s.startUploads(ctx)
	defer stopUploads()

	for {
		select {
		case <-ctx.Done():
			if err := server.Unmount(); err != nil {
				// Usually a terminal or program is still in the folder.
				s.logger().Warn("the folder is in use; detaching it anyway", "err", err)
				if err := detach(s.Dir); err != nil {
					return fmt.Errorf("unmounting %s: %w", s.Dir, err)
				}
				// Do not wait: it is not over until that program leaves.
			} else {
				<-unmounted
				if s.Uploader != nil {
					s.Uploader.Edits.Unmounted()
				}
			}
			stopUploads()
			s.lastPush(ctx)
			return nil
		case <-unmounted:
			return errors.New("the filesystem was unmounted from outside")
		case <-ticker.C:
			if err := s.refresh(ctx); err != nil && ctx.Err() == nil {
				s.logger().Warn("could not refresh the drive", "err", err)
			}
			s.wakeKeeper() // for what changed, and what failed before
			if err := s.trim(ctx); err != nil && ctx.Err() == nil {
				s.trimFailed.Do(func() {
					s.logger().Warn("could not keep downloaded files under the limit", "err", err)
				})
			}
		}
	}
}

// detach removes the mount from dir at once, even if programs are using it.
// They keep what they have open until this process ends. ("Lazy unmount".)
func detach(dir string) error {
	out, err := exec.Command("fusermount3", "-uz", dir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// startUploads begins uploading local changes in the background, small and
// large files separately. The returned function stops it and waits until it
// has stopped; calling it again does nothing.
func (s *Service) startUploads(ctx context.Context) (stop func()) {
	if s.Uploader == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, class := range []edits.Size{edits.Small, edits.Large} {
		wg.Go(func() { s.uploadLoop(ctx, class) })
	}
	return func() {
		cancel()
		wg.Wait()
	}
}

// uploadLoop uploads the changes of one class as they become due, until ctx
// is done.
func (s *Service) uploadLoop(ctx context.Context, class edits.Size) {
	interval := orDefault(s.PushInterval, DefaultPushInterval)
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			next := interval
			if err := s.Uploader.Push(ctx, class); err != nil && ctx.Err() == nil {
				next = orDefault(s.RetryInterval, DefaultRetryInterval)
				s.logger().Warn("could not upload local changes; will try again", "in", next, "err", err)
			}
			timer.Reset(next)
		}
	}
}

// lastPush uploads what is left after unmounting, without waiting for the
// usual delay: we are stopping. What fails is kept and uploaded
// the next time.
func (s *Service) lastPush(ctx context.Context) {
	if s.Uploader == nil {
		return
	}
	// ctx is already canceled: that is why we are stopping.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastPushTimeout)
	defer cancel()

	if err := s.Uploader.PushAll(ctx); err != nil {
		s.logger().Warn("some local changes were not uploaded; they are saved and will be uploaded next time", "err", err)
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// refresh applies OneDrive's changes to the metadata and drops cached
// contents that are no longer current.
func (s *Service) refresh(ctx context.Context) error {
	var res meta.Result
	update := func() (err error) {
		res, err = s.Refresher.Refresh(ctx)
		return err
	}
	var err error
	if s.Uploader != nil {
		err = s.Uploader.Edits.Exclusive(update)
	} else {
		err = update()
	}
	if err != nil {
		return err
	}
	for _, id := range append(res.Changed, res.Removed...) {
		if err := s.Cache.Remove(id); err != nil {
			s.logger().Warn("could not drop cached content", "id", id, "err", err)
		}
	}
	for _, id := range res.Folders {
		s.folderChanged(ctx, id)
	}
	if res.Skipped > 0 {
		s.logger().Warn("ignored items with unsafe names", "count", res.Skipped)
	}
	return nil
}

// trim frees the files that were used longest ago if all of them take up more
// than CacheLimit. Those always kept do not count.
func (s *Service) trim(ctx context.Context) error {
	if s.CacheLimit == nil {
		return nil
	}
	limit, err := s.CacheLimit()
	if err != nil || limit == 0 {
		return err
	}
	used, err := s.Cache.Used()
	if err != nil || used <= limit {
		return err
	}
	ids, err := s.State.IDs(ctx)
	if err != nil {
		return err
	}
	kept, err := s.State.KeptFiles(ctx)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(kept))
	for _, it := range kept {
		keep[it.ID] = true
	}
	_, err = s.Cache.Trim(limit, ids, keep)
	return err
}

// notifyTimeout limits how long a desktop that does not answer can hold us up.
const notifyTimeout = 5 * time.Second

// folderChanged tells the desktop that the folder with the given ID changed.
// Failing is not serious: the user can reload it by hand.
func (s *Service) folderChanged(ctx context.Context, id string) {
	if s.Notifier == nil || !s.mounted.Load() {
		return
	}
	path, err := s.State.Path(ctx, id)
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, notifyTimeout)
		defer cancel()
		err = s.Notifier.FolderChanged(ctx, filepath.Join(s.Dir, filepath.FromSlash(path)))
	}
	if err != nil && ctx.Err() == nil {
		s.folderFailed.Do(func() {
			s.logger().Warn("could not tell the desktop about a change; open folders need a manual reload", "err", err)
		})
	}
}

// conflict tells the user about a conflict copy, which is in the log as well.
func (s *Service) conflict(ctx context.Context, c edits.Conflict) {
	s.folderChanged(ctx, c.FolderID)
	if s.Notifier == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, notifyTimeout)
	defer cancel()
	if err := s.Notifier.Conflict(ctx, c.Name, c.SavedAs); err != nil {
		s.noticeFailed.Do(func() {
			s.logger().Warn("could not show a notification; conflicts are only reported here", "err", err)
		})
	}
}

// prepareDir creates the mount point if needed and checks it is empty. If a
// Syncline that was killed left a dead mount there, it removes it.
func prepareDir(dir string) error {
	// Checked first because MkdirAll hides it behind "file exists".
	if _, err := os.Stat(dir); errors.Is(err, syscall.ENOTCONN) {
		if err := removeDeadMount(dir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }() // read-only directory handle: nothing to lose

	_, err = f.Readdirnames(1)
	switch {
	case errors.Is(err, io.EOF):
		return nil // empty
	case err != nil:
		return err
	default:
		return fmt.Errorf("%s: %w", dir, ErrFolderNotEmpty)
	}
}

// removeDeadMount removes the mount of a program that no longer runs
// ("transport endpoint is not connected") from dir, if it was Syncline.
func removeDeadMount(dir string) error {
	mounts, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return fmt.Errorf("reading what is mounted: %w", err)
	}
	if kind := mountedAs(string(mounts), dir); kind != "fuse.syncline" {
		return fmt.Errorf("%s is the dead mount of another program (%s)", dir, kind)
	}
	if err := detach(dir); err != nil {
		return fmt.Errorf("removing the dead mount on %s: %w", dir, err)
	}
	return nil
}

// mountedAs returns the type of the filesystem mounted on dir, or "" if there
// is none. mounts is the content of /proc/self/mounts: one mount per line, with
// its source, folder and type; spaces in names are written as \040.
func mountedAs(mounts, dir string) string {
	kind := ""
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for line := range strings.Lines(mounts) {
		fields := strings.Fields(line)
		if len(fields) >= 3 && unescape.Replace(fields[1]) == dir {
			kind = fields[2] // the last one is on top
		}
	}
	return kind
}

func (s *Service) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
