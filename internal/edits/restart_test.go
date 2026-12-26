package edits

import (
	"errors"
	"testing"
	"time"
)

// An unfinished upload keeps its name taken on OneDrive. After a restart, that
// must not be mistaken for a file of someone else.
func TestRestartDuringLargeUpload(t *testing.T) {
	offline := errors.New("offline")
	for _, tt := range []struct {
		name   string
		change func(t *testing.T, f *fixture, id string) // after the restart
		want   string                                    // new.iso on the drive
	}{
		{"same content", func(*testing.T, *fixture, string) {}, big},
		{"now small", func(t *testing.T, f *fixture, id string) { f.save(t, id, "tiny") }, "tiny"},
		{"deleted", func(t *testing.T, f *fixture, id string) {
			if err := f.edits.Remove(ctx, id); err != nil {
				t.Fatal(err)
			}
		}, "(none)"},
		{"cancel fails at first", func(t *testing.T, f *fixture, _ string) {
			f.drive.cancelErr = offline
			f.now = f.now.Add(3 * time.Second)
			if err := f.up.Push(ctx, Large); !errors.Is(err, offline) {
				t.Errorf("Push() error = %v, want %v", err, offline)
			}
			f.drive.cancelErr = nil
		}, big},
		{"already forgotten by OneDrive", func(_ *testing.T, f *fixture, _ string) { clear(f.drive.sessions) }, big},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			id := f.create(t, "docs", "new.iso", big)
			f.drive.onFragment = func(n int) error {
				if n == 3 {
					return offline
				}
				return nil
			}
			f.now = f.now.Add(3 * time.Second)
			if err := f.up.Push(ctx, Large); !errors.Is(err, offline) {
				t.Fatalf("Push() error = %v, want %v", err, offline)
			}

			f.reopen(t)
			f.up = &Uploader{Edits: f.edits, Remote: f.drive, Delay: f.up.Delay, LargeFile: f.up.LargeFile}
			tt.change(t, f, id)
			f.push(t)

			if got := f.drive.named("docs", "new.iso"); got != tt.want {
				t.Errorf("new.iso = %q, want %q", got, tt.want)
			}
			if got := f.drive.named("docs", "new (conflict 2026-12-25).iso"); got != "(none)" {
				t.Errorf("a false conflict copy was made: %q", got)
			}
			if len(f.drive.sessions) != 0 || len(f.pending(t)) != 0 {
				t.Errorf("%d unfinished uploads, pending %v; want none", len(f.drive.sessions), f.pending(t))
			}
		})
	}
}
