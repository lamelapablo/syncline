// Package mount runs Syncline's files-on-demand service: it brings the
// metadata up to date, mounts the filesystem, keeps refreshing in the
// background and unmounts when told to stop.
package mount

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"syscall"
	"time"

	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/fusefs"
	"github.com/lamelapablo/syncline/internal/meta"
	"github.com/lamelapablo/syncline/internal/state"
)

// ErrFolderNotEmpty means the mount point holds files. Mounting over them
// would hide them, so Syncline refuses.
var ErrFolderNotEmpty = errors.New("folder is not empty")

// DefaultInterval is how often the metadata is refreshed while mounted.
const DefaultInterval = time.Minute

// Service mounts OneDrive on Dir and keeps it current.
type Service struct {
	Dir       string
	State     *state.Store
	Refresher *meta.Refresher
	Cache     *cache.Cache
	Interval  time.Duration // DefaultInterval if zero
	Logger    *slog.Logger  // nil discards log messages
	OnReady   func()        // called once the filesystem is mounted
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

	server, err := fusefs.Mount(ctx, s.Dir, &fusefs.FS{State: s.State, Contents: s.Cache, Logger: s.Logger})
	if err != nil {
		return err
	}
	if s.OnReady != nil {
		s.OnReady()
	}

	// Wait returns when the filesystem is unmounted, by us or from outside.
	unmounted := make(chan struct{})
	go func() {
		server.Wait()
		close(unmounted)
	}()

	interval := s.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			if err := server.Unmount(); err != nil {
				return fmt.Errorf("unmounting %s: %w", s.Dir, err)
			}
			<-unmounted
			return nil
		case <-unmounted:
			return errors.New("the filesystem was unmounted from outside")
		case <-ticker.C:
			if err := s.refresh(ctx); err != nil && ctx.Err() == nil {
				s.logger().Warn("could not refresh the drive", "err", err)
			}
		}
	}
}

// refresh applies OneDrive's changes to the metadata and drops cached
// contents that are no longer current.
func (s *Service) refresh(ctx context.Context) error {
	res, err := s.Refresher.Refresh(ctx)
	if err != nil {
		return err
	}
	for _, id := range append(res.Changed, res.Removed...) {
		if err := s.Cache.Remove(id); err != nil {
			s.logger().Warn("could not drop cached content", "id", id, "err", err)
		}
	}
	if res.Skipped > 0 {
		s.logger().Warn("ignored items with unsafe names", "count", res.Skipped)
	}
	return nil
}

// prepareDir creates the mount point if needed and checks it is empty.
func prepareDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		if errors.Is(err, syscall.ENOTCONN) {
			return staleMount(dir)
		}
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	f, err := os.Open(dir)
	if err != nil {
		if errors.Is(err, syscall.ENOTCONN) {
			return staleMount(dir)
		}
		return err
	}
	defer func() { _ = f.Close() }() // read-only directory handle: nothing to lose

	_, err = f.Readdirnames(1)
	switch {
	case errors.Is(err, io.EOF):
		return nil // empty
	case errors.Is(err, syscall.ENOTCONN):
		return staleMount(dir)
	case err != nil:
		return err
	default:
		return fmt.Errorf("%s: %w", dir, ErrFolderNotEmpty)
	}
}

// staleMount explains a mount left behind by a Syncline that did not exit
// cleanly ("transport endpoint is not connected").
func staleMount(dir string) error {
	return fmt.Errorf("%s is still mounted from an earlier run; unmount it with: fusermount3 -u %s", dir, dir)
}

func (s *Service) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
