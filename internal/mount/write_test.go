package mount

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/graph"
)

// The upload half of fakeRemote. Uploads show up in contents, by item ID.

func (f *fakeRemote) Item(_ context.Context, id string) (graph.DriveItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.uploadErr != nil {
		return graph.DriveItem{}, f.uploadErr
	}
	for _, it := range f.result.Items {
		if it.ID == id {
			return it, nil
		}
	}
	return graph.DriveItem{}, &graph.APIError{StatusCode: 404}
}

func (f *fakeRemote) ReplaceFile(_ context.Context, id string, r io.Reader, size int64) (graph.DriveItem, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return graph.DriveItem{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads++
	f.contents[id] = string(data)
	for i, it := range f.result.Items {
		if it.ID == id {
			it.CTag, it.Size = fmt.Sprintf("up-%d", f.uploads), size
			f.result.Items[i] = it
			return it, nil
		}
	}
	return graph.DriveItem{}, &graph.APIError{StatusCode: 404}
}

func (f *fakeRemote) CreateFile(context.Context, string, string, io.Reader, int64) (graph.DriveItem, error) {
	return graph.DriveItem{}, errors.New("unexpected CreateFile")
}

func (f *fakeRemote) content(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.contents[id]
}

// newWritableService serves a.txt containing "hello" and accepts writes,
// uploading them after delay.
func newWritableService(t *testing.T, delay time.Duration) *testService {
	t.Helper()
	remote := &fakeRemote{}
	remote.set(graph.DeltaResult{
		Items:     []graph.DriveItem{rootItem(), fileItem("a", "a.txt", "v1", 5)},
		DeltaLink: "link-1",
	}, map[string]string{"a": "hello"})
	ts := newTestService(t, remote)
	e, err := edits.Open(context.Background(), edits.Config{
		Dir: filepath.Join(t.TempDir(), "edits"), State: ts.svc.State, Cache: ts.cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	ts.svc.Uploader = &edits.Uploader{Edits: e, Remote: remote, Delay: delay}
	ts.svc.PushInterval = 10 * time.Millisecond
	return ts
}

func readString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunUploadsEdits(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, 20*time.Millisecond)
	ts.start(t)
	path := filepath.Join(ts.dir, "a.txt")

	// The real programs, because each opens files in its own way.
	steps := []struct {
		name, script, want string
	}{
		{"overwrite", `printf 'a longer text' > "$1"`, "a longer text"},
		{"append", `printf '!' >> "$1"`, "a longer text!"},
		{"truncate", `truncate -s 8 "$1"`, "a longer"},
		{"copy over, with dates", `printf 'copied' > "$2" && cp -p "$2" "$1"`, "copied"},
		{"empty", `: > "$1"`, ""},
	}
	for _, step := range steps {
		out, err := exec.Command("sh", "-c", step.script, "sh", path, filepath.Join(t.TempDir(), "src")).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", step.name, err, out)
		}
		if got := readString(t, path); got != step.want {
			t.Errorf("%s: read back %q, want %q", step.name, got, step.want)
		}
		if info, err := os.Stat(path); err != nil || info.Size() != int64(len(step.want)) {
			t.Errorf("%s: Stat() = %v, %v; want size %d", step.name, info, err, len(step.want))
		}
		eventually(t, func() error {
			if got := ts.remote.content("a"); got != step.want {
				return fmt.Errorf("%s: OneDrive has %q, want %q", step.name, got, step.want)
			}
			return nil
		})
	}
}

func TestRunUploadsWhatIsLeftWhenStopping(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, time.Hour) // would never be due
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	ts.svc.OnReady = func() { close(ready) }
	done := make(chan error, 1)
	go func() { done <- ts.svc.Run(ctx) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Run() ended before mounting: %v", err)
	}

	werr := os.WriteFile(filepath.Join(ts.dir, "a.txt"), []byte("last words"), 0o644)
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run() error = %v", err)
	}
	if werr != nil {
		t.Fatal(werr)
	}
	if got := ts.remote.content("a"); got != "last words" {
		t.Errorf("OneDrive has %q, want the last save", got)
	}
}

func TestRunRetriesFailedUploads(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, 0)
	ts.svc.RetryInterval = 30 * time.Millisecond
	ts.remote.failUploads(errors.New("offline"))
	ts.start(t)
	path := filepath.Join(ts.dir, "a.txt")
	if err := os.WriteFile(path, []byte("offline edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := readString(t, path); got != "offline edit" {
		t.Errorf("read back %q while offline, want the edit", got)
	}

	ts.remote.failUploads(nil)
	eventually(t, func() error {
		if got := ts.remote.content("a"); got != "offline edit" {
			return fmt.Errorf("OneDrive has %q, want the edit", got)
		}
		return nil
	})
}

func TestOtherWritesAreStillRejected(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, time.Hour)
	ts.start(t)
	path := filepath.Join(ts.dir, "a.txt")

	for name, err := range map[string]error{
		"create": os.WriteFile(filepath.Join(ts.dir, "new.txt"), []byte("x"), 0o644),
		"mkdir":  os.Mkdir(filepath.Join(ts.dir, "new"), 0o755),
		"rename": os.Rename(path, filepath.Join(ts.dir, "b.txt")),
		"remove": os.Remove(path),
	} {
		if err == nil {
			t.Errorf("%s succeeded, want an error", name)
		}
	}
	if err := os.Truncate(path, graph.MaxSimpleUpload+1); !errors.Is(err, syscall.EFBIG) {
		t.Errorf("growing over the limit: error = %v, want EFBIG", err)
	}
	if got := readString(t, path); got != "hello" {
		t.Errorf("a.txt = %q after the rejected writes, want it untouched", got)
	}
}
