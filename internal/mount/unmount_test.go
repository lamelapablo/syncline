package mount

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
)

// abandonDirEnv makes this test binary mount the given folder and wait to be
// killed, instead of running the tests.
const abandonDirEnv = "SYNCLINE_TEST_ABANDON_DIR"

func TestRunUnmountsFolderInUse(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	ts.svc.OnReady = func() { close(ready) }
	done := make(chan error, 1)
	go func() { done <- ts.svc.Run(ctx) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Run() ended before mounting: %v", err)
	}

	// Like a terminal whose current directory is inside the mount.
	inUse, err := os.Open(ts.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = inUse.Close() }()
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run() error = %v, want a clean stop", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run() did not stop while the folder was in use")
	}
	if err := prepareDir(ts.dir); err != nil {
		t.Errorf("prepareDir() after stopping = %v, want the folder ready to mount again", err)
	}
}

// TestAbandonMount is not a test: see abandonDirEnv.
func TestAbandonMount(t *testing.T) {
	dir := os.Getenv(abandonDirEnv)
	if dir == "" {
		t.Skip("helper for TestPrepareDirRemovesStaleMount")
	}
	remote := &fakeRemote{}
	remote.set(graph.DeltaResult{Items: []graph.DriveItem{rootItem()}, DeltaLink: "link"}, nil)
	ts := newTestService(t, remote)
	ts.svc.Dir = dir
	ts.svc.OnReady = func() {
		if err := os.WriteFile(dir+".ready", nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	_ = ts.svc.Run(context.Background()) // until killed
}

func TestPrepareDirRemovesStaleMount(t *testing.T) {
	requireFUSE(t)
	dir := filepath.Join(t.TempDir(), "OneDrive")
	cmd := exec.Command(os.Args[0], "-test.run=^TestAbandonMount$", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), abandonDirEnv+"="+dir, "TMPDIR="+t.TempDir())
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("fusermount3", "-uz", dir).Run() })
	eventually(t, func() error {
		_, err := os.Stat(dir + ".ready")
		return err
	})
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait() // reports the kill

	if _, err := os.Stat(dir); !errors.Is(err, syscall.ENOTCONN) {
		t.Fatalf("Stat() error = %v, want a dead mount; the test proves nothing", err)
	}
	if err := prepareDir(dir); err != nil {
		t.Errorf("prepareDir() error = %v, want the dead mount removed", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("ReadDir() = %v, %v; want an empty folder", entries, err)
	}
}

func TestMountedAs(t *testing.T) {
	const mounts = `/dev/sdd / ext4 rw 0 0
syncline /home/ada/My\040Drive fuse.syncline rw 0 0
ada@host:/ /home/ada/remote fuse.sshfs rw 0 0
`
	for dir, want := range map[string]string{
		"/home/ada/My Drive": "fuse.syncline",
		"/home/ada/remote":   "fuse.sshfs",
		"/home/ada":          "",
	} {
		if got := mountedAs(mounts, dir); got != want {
			t.Errorf("mountedAs(%q) = %q, want %q", dir, got, want)
		}
	}
}
