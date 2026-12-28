package mount

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
		if it.ID == id && it.Deleted == nil {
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
			it.CTag, it.Size, it.LastModified = fmt.Sprintf("up-%d", f.uploads), size, received()
			f.result.Items[i] = it
			return it, nil
		}
	}
	return graph.DriveItem{}, &graph.APIError{StatusCode: 404}
}

// received is the date OneDrive gives to an upload that arrives now. It is a
// bit late, to be told apart from the file's own.
func received() time.Time { return time.Now().Add(3 * time.Second).Truncate(time.Second) }

func (f *fakeRemote) SetModTime(_ context.Context, id, cTag string, date time.Time) (graph.DriveItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, it := range f.result.Items {
		if it.ID == id && it.CTag == cTag {
			f.result.Items[i].LastModified = date.Truncate(time.Second)
			return f.result.Items[i], nil
		}
	}
	return graph.DriveItem{}, &graph.APIError{StatusCode: 412}
}

// add appends a new item. f.mu must be held.
func (f *fakeRemote) add(it graph.DriveItem, parent string) (graph.DriveItem, error) {
	for _, other := range f.result.Items {
		if other.Deleted == nil && other.Name == it.Name && other.ParentReference != nil && other.ParentReference.ID == parent {
			return graph.DriveItem{}, &graph.APIError{StatusCode: 409}
		}
	}
	f.created++
	it.ID = fmt.Sprintf("new-%d", f.created)
	it.ParentReference = &graph.ItemReference{ID: parent}
	f.result.Items = append(f.result.Items, it)
	return it, nil
}

func (f *fakeRemote) CreateFile(_ context.Context, parent, name string, r io.Reader, size int64) (graph.DriveItem, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return graph.DriveItem{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads++
	it, err := f.add(graph.DriveItem{Name: name, File: &graph.File{}, Size: size,
		CTag: fmt.Sprintf("up-%d", f.uploads), LastModified: received()}, parent)
	if err == nil {
		f.contents[it.ID] = string(data)
	}
	return it, err
}

func (f *fakeRemote) CreateFolder(_ context.Context, parent, name string) (graph.DriveItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.add(graph.DriveItem{Name: name, Folder: &graph.Folder{}}, parent)
}

func (f *fakeRemote) Move(_ context.Context, id, parent, name string) (graph.DriveItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, it := range f.result.Items {
		if it.ID == id {
			it.Name, it.ParentReference = name, &graph.ItemReference{ID: parent}
			f.result.Items[i] = it
			return it, nil
		}
	}
	return graph.DriveItem{}, &graph.APIError{StatusCode: 404}
}

func (f *fakeRemote) Delete(_ context.Context, id, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, it := range f.result.Items {
		if it.ID == id {
			f.result.Items[i] = graph.DriveItem{ID: id, Deleted: &graph.Deleted{}}
			return nil
		}
	}
	return &graph.APIError{StatusCode: 404}
}

func (f *fakeRemote) content(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.contents[id]
}

// Upload sessions: the URL is what to do, and the bytes stay in the session.

func (f *fakeRemote) StartCreate(_ context.Context, parent, name string) (string, error) {
	return "create/" + parent + "/" + name, nil
}

func (f *fakeRemote) StartReplace(_ context.Context, id string) (string, error) {
	return "replace/" + id, nil
}

func (f *fakeRemote) CancelSession(context.Context, string) error { return nil }

func (f *fakeRemote) SendSession(ctx context.Context, uploadURL string, r io.ReaderAt, size int64, before func(int64, bool) error) (graph.DriveItem, error) {
	f.mu.Lock()
	gate := f.largeGate
	f.mu.Unlock()
	if err := before(0, false); err != nil {
		return graph.DriveItem{}, err
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return graph.DriveItem{}, ctx.Err()
		}
	}
	if err := before(size/2, true); err != nil {
		return graph.DriveItem{}, err
	}
	content := io.NewSectionReader(r, 0, size)
	op, target, _ := strings.Cut(uploadURL, "/")
	if op == "replace" {
		return f.ReplaceFile(ctx, target, content, size)
	}
	parent, name, _ := strings.Cut(target, "/")
	return f.CreateFile(ctx, parent, name, content, size)
}

// tree lists the drive's files as "folder/name" → content; folders end in "/".
func (f *fakeRemote) tree() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := map[string]graph.DriveItem{}
	for _, it := range f.result.Items {
		items[it.ID] = it
	}
	files := map[string]string{}
	for _, it := range f.result.Items {
		if it.Deleted != nil || it.ParentReference == nil {
			continue
		}
		path := it.Name
		if it.Folder != nil {
			path += "/"
		}
		for up := items[it.ParentReference.ID]; up.ParentReference != nil; up = items[up.ParentReference.ID] {
			path = up.Name + "/" + path
		}
		files[path] = f.contents[it.ID]
	}
	return files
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
		Dir: filepath.Join(t.TempDir(), "edits"), State: ts.svc.State, Cache: ts.cache, Remote: remote,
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

func TestWriteOverLimitIsRejected(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, time.Hour)
	ts.start(t)
	path := filepath.Join(ts.dir, "a.txt")
	if err := os.Truncate(path, graph.MaxFileSize+1); !errors.Is(err, syscall.EFBIG) {
		t.Errorf("growing over the limit: error = %v, want EFBIG", err)
	}
	if got := readString(t, path); got != "hello" {
		t.Errorf("a.txt = %q after the rejected write, want it untouched", got)
	}
}

// TestRunFollowsPrograms runs real programs in the mount, one after another,
// while refreshes and uploads run in the background, and checks that OneDrive
// ends up like the folder.
func TestRunFollowsPrograms(t *testing.T) {
	requireFUSE(t)
	steps := []struct {
		name, needs, script string
		want                map[string]string
	}{
		{"new file", "", `printf new > b.txt`, map[string]string{"a.txt": "hello", "b.txt": "new"}},
		{"append at once", "", `printf 1 > b.txt; printf 2 >> b.txt; sleep 0.1; printf 3 >> b.txt`,
			map[string]string{"a.txt": "hello", "b.txt": "123"}},
		{"copy a folder", "", `mkdir "$TMP/src" && printf x > "$TMP/src/x" && printf y > "$TMP/src/y" && cp -rp "$TMP/src" dir`,
			map[string]string{"a.txt": "hello", "b.txt": "123", "dir/": "", "dir/x": "x", "dir/y": "y"}},
		{"move and rename", "", `mv b.txt dir/c.txt && mv dir/x x && mv dir folder`,
			map[string]string{"a.txt": "hello", "x": "x", "folder/": "", "folder/c.txt": "123", "folder/y": "y"}},
		{"move over", "", `mv -f x folder/y`,
			map[string]string{"a.txt": "hello", "folder/": "", "folder/c.txt": "123", "folder/y": "x"}},
		{"move from another disk", "", `printf z > "$TMP/z" && mv "$TMP/z" z`,
			map[string]string{"a.txt": "hello", "folder/": "", "folder/c.txt": "123", "folder/y": "x", "z": "z"}},
		{"delete", "", `rm -r folder z`, map[string]string{"a.txt": "hello"}},
		{"save through a temporary file", "", `printf saved > .a.tmp && mv -f .a.tmp a.txt`,
			map[string]string{"a.txt": "saved"}},
		{"sed -i", "sed", `sed -i s/saved/edited/ a.txt`, map[string]string{"a.txt": "edited"}},
		{"vim", "vim", `vim -u NONE -i NONE -N -es -c 'set swapfile noeol nofixeol' -c 's/edited/from vim/' -c 'x' a.txt </dev/null`,
			map[string]string{"a.txt": "from vim"}},
		{"vim with a backup", "vim", `vim -u NONE -i NONE -N -es -c 'set backup backupskip= backupcopy=no noeol nofixeol' -c 's/vim/VIM/' -c 'x' a.txt </dev/null`,
			map[string]string{"a.txt": "from VIM", "a.txt~": "from vim"}},
	}
	for _, delay := range []time.Duration{0, 60 * time.Millisecond} {
		t.Run(fmt.Sprintf("upload after %v", delay), func(t *testing.T) {
			// Not parallel: while one part has a file of its mount open, the
			// other could start a program. A new process may close such files
			// before Go considers it started, and closing them needs an answer
			// from this process, which is waiting. Only a process that uses the
			// folder it serves can hang like this; Syncline does not.
			ts := newWritableService(t, delay)
			ts.start(t)
			for _, step := range steps {
				if step.needs != "" {
					if _, err := exec.LookPath(step.needs); err != nil {
						continue
					}
				}
				// Not cmd.Dir: the new process would enter the mount before this
				// one, which serves it, is free to answer, and both would hang.
				cmd := exec.Command("sh", "-ec", `cd "$0"; `+step.script, ts.dir)
				cmd.Env = append(os.Environ(), "TMP="+t.TempDir())
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", step.name, err, out)
				}
				if got := localTree(t, ts.dir); !maps.Equal(got, step.want) {
					t.Errorf("%s: folder = %q, want %q", step.name, got, step.want)
				}
				eventually(t, func() error {
					if got := ts.remote.tree(); !maps.Equal(got, step.want) {
						return fmt.Errorf("%s: OneDrive = %q, want %q", step.name, got, step.want)
					}
					return nil
				})
			}
		})
	}
}

// localTree is like fakeRemote.tree for a folder on disk.
func localTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		rel := strings.TrimPrefix(path, root+"/")
		if d.IsDir() {
			files[rel+"/"] = ""
			return nil
		}
		data, err := os.ReadFile(path)
		files[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestNewFileStaysOpenAcrossUpload(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, 0)
	ts.start(t)
	path := filepath.Join(ts.dir, "new.txt")
	if err := os.WriteFile(path, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	eventually(t, func() error {
		if _, ok := ts.remote.tree()["new.txt"]; !ok {
			return errors.New("new.txt was not uploaded")
		}
		return nil
	})
	time.Sleep(1200 * time.Millisecond) // let the kernel's cached names expire

	if info, err := f.Stat(); err != nil || info.Size() != 3 {
		t.Errorf("Stat() on the open file = %v, %v; want it to work", info, err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("the file has another inode after the upload (%v)", err)
	}
}

func TestRefusedOperations(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, 0)
	ts.start(t)
	at := func(name string) string { return filepath.Join(ts.dir, name) }
	for _, tt := range []struct {
		name string
		err  error
		want syscall.Errno
	}{
		{"name OneDrive refuses", os.WriteFile(at("a:b"), nil, 0o644), syscall.EINVAL},
		{"trash folder", os.Mkdir(at(".Trash-1000"), 0o700), syscall.EINVAL},
		{"existing folder", os.Mkdir(at("a.txt"), 0o755), syscall.EEXIST},
		{"missing file", os.Remove(at("missing")), syscall.ENOENT},
	} {
		if !errors.Is(tt.err, tt.want) {
			t.Errorf("%s: error = %v, want %v", tt.name, tt.err, tt.want)
		}
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(ts.dir, &st); err != nil || st.Bavail == 0 {
		t.Errorf("free space = %d, %v; want the local disk's", st.Bavail, err)
	}
}

func TestLargeUploadDoesNotBlockTheRest(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, 0)
	ts.svc.Uploader.LargeFile = 100
	gate := make(chan struct{})
	ts.remote.mu.Lock()
	ts.remote.largeGate = gate
	ts.remote.mu.Unlock()
	ts.start(t)
	at := func(name string) string { return filepath.Join(ts.dir, name) }
	large := strings.Repeat("0123456789", 100)
	if err := os.WriteFile(at("large"), []byte(large), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // its upload starts, and waits at the gate

	// Meanwhile: a small upload, a folder, a rename and a change on OneDrive.
	if err := os.WriteFile(at("small"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(at("dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(at("a.txt"), at("dir/a.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.remote.CreateFile(context.Background(), "root", "from-windows", strings.NewReader("w"), 1); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		if got := ts.remote.tree(); got["small"] != "s" || got["dir/a.txt"] != "hello" {
			return fmt.Errorf("OneDrive = %q, want the small changes there", got)
		}
		_, err := os.Stat(at("from-windows"))
		return err
	})
	if _, ok := ts.remote.tree()["large"]; ok {
		t.Fatal("the large file was uploaded before the gate opened; the test proves nothing")
	}

	close(gate)
	eventually(t, func() error {
		if ts.remote.tree()["large"] != large {
			return errors.New("the large file did not arrive")
		}
		return nil
	})
}

func TestDateStaysAfterUpload(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, 0)
	ts.start(t)
	path := filepath.Join(ts.dir, "new.txt")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, func() error {
		if ts.remote.tree()["new.txt"] != "x" {
			return errors.New("not uploaded")
		}
		return nil
	})
	// Long enough for refreshes, and for the kernel to ask again.
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		now, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !now.ModTime().Equal(before.ModTime()) {
			t.Fatalf("date = %v, want it to stay %v", now.ModTime(), before.ModTime())
		}
	}
}

func TestRunNotifiesConflicts(t *testing.T) {
	requireFUSE(t)
	ts := newWritableService(t, 0)
	notes := make(fakeNotifier, 100)
	ts.svc.Notifier = notes
	ts.svc.Interval = time.Hour // so that the change on OneDrive is not seen first
	ts.start(t)
	if _, err := ts.remote.ReplaceFile(context.Background(), "a", strings.NewReader("theirs"), 6); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ts.dir, "a.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for range 2 {
		select {
		case note := <-notes:
			got[note] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("notified %v, want the folder and the conflict", got)
		}
	}
	copied := "a (conflict " + time.Now().Format(time.DateOnly) + ").txt"
	if !got[ts.dir] || !got["a.txt -> "+copied] {
		t.Errorf("notified %v, want the folder and %s", got, copied)
	}
}
