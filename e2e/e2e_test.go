package e2e

import (
	"bytes"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// waitFor waits until the drive has exactly these files.
func (c *computer) waitFor(drive *oneDrive, want map[string]string) {
	c.t.Helper()
	deadline := time.Now().Add(patience)
	for !maps.Equal(drive.files(), want) {
		if time.Now().After(deadline) {
			c.t.Fatalf("OneDrive has %q, want %q", drive.files(), want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestSignIn(t *testing.T) {
	requireTools(t)
	t.Parallel()
	c := newComputer(t, newOneDrive(map[string]string{"Docs/a.txt": "a", "b.txt": "b"}))
	c.must(os.Remove(c.tokenPath()))

	out := c.run("login")
	for _, want := range []string{"https://login.test/device", "ABCD-1234", "Signed in."} {
		if !strings.Contains(out, want) {
			t.Errorf("login printed %q, want it to have %q", out, want)
		}
	}
	if strings.Contains(out, accessToken) || strings.Contains(out, refreshToken) {
		t.Errorf("login printed a token: %q", out)
	}
	info, err := os.Stat(c.tokenPath())
	c.must(err)
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode of the token = %o, want 600", got)
	}
	if out := c.run("whoami"); !strings.Contains(out, "ada@example.com") {
		t.Errorf("whoami printed %q", out)
	}
	if out := c.run("ls"); !strings.Contains(out, "Docs") || !strings.Contains(out, "b.txt") {
		t.Errorf("ls printed %q", out)
	}
}

func TestFilesAreDownloadedWhenOpened(t *testing.T) {
	requireTools(t)
	t.Parallel()
	drive := newOneDrive(map[string]string{"Docs/a.txt": "one", "Docs/Deep/b.txt": "two", "c d#.txt": "three"})
	c := newComputer(t, drive)
	c.signIn(time.Now().Add(-time.Hour)) // it also has to renew the token
	c.start()

	entries, err := os.ReadDir(c.path("Docs"))
	c.must(err)
	if len(entries) != 2 || entries[0].Name() != "Deep" || entries[1].Name() != "a.txt" {
		t.Errorf("Docs has %v, want Deep and a.txt", entries)
	}
	if n := drive.downloaded("Docs/a.txt"); n != 0 {
		t.Errorf("listing downloaded the file %d times", n)
	}
	for range 2 {
		if got := c.read("Docs/a.txt"); got != "one" {
			t.Errorf("Docs/a.txt = %q, want %q", got, "one")
		}
	}
	if n := drive.downloaded("Docs/a.txt"); n != 1 {
		t.Errorf("downloads = %d, want 1 for two reads", n)
	}
	if got := c.read("c d#.txt"); got != "three" {
		t.Errorf("c d#.txt = %q, want %q", got, "three")
	}

	// Without a connection, what was downloaded still opens.
	c.network.setOffline(true)
	if got := c.read("Docs/a.txt"); got != "one" {
		t.Errorf("offline, Docs/a.txt = %q, want %q", got, "one")
	}
	if _, err := os.ReadFile(c.path("Docs/Deep/b.txt")); err == nil {
		t.Error("offline, a file that was not downloaded opened")
	}
}

func TestDamagedDownloadIsRepeated(t *testing.T) {
	requireTools(t)
	t.Parallel()
	drive := newOneDrive(map[string]string{"a.txt": "one"})
	drive.damage = 1
	c := newComputer(t, drive)
	c.start()
	if got := c.read("a.txt"); got != "one" {
		t.Errorf("a.txt = %q, want %q", got, "one")
	}
	if n := drive.downloaded("a.txt"); n != 2 {
		t.Errorf("downloads = %d, want 2", n)
	}
}

func TestChangesReachOneDrive(t *testing.T) {
	requireTools(t)
	t.Parallel()
	drive := newOneDrive(map[string]string{
		"edit.txt": "before", "rename.txt": "r", "move.txt": "m", "delete.txt": "d", "Old/x.txt": "x", "keep.txt": "k",
	})
	c := newComputer(t, drive)
	c.start()

	c.write("edit.txt", "after")
	c.must(os.Mkdir(c.path("New"), 0o755))
	c.write("New/created.txt", "hello")
	c.write("empty.txt", "")
	c.must(os.Rename(c.path("rename.txt"), c.path("renamed.txt")))
	c.must(os.Rename(c.path("move.txt"), c.path("New/move.txt")))
	c.must(os.Remove(c.path("delete.txt")))
	c.must(os.RemoveAll(c.path("Old")))
	// As many editors save: a new file takes the place of the old one.
	c.write("keep.txt.tmp", "saved")
	c.must(os.Rename(c.path("keep.txt.tmp"), c.path("keep.txt")))

	c.waitFor(drive, map[string]string{
		"edit.txt": "after", "New/": "", "New/created.txt": "hello", "empty.txt": "",
		"renamed.txt": "r", "New/move.txt": "m", "keep.txt": "saved",
	})
	c.eventually("status to say that all is uploaded", func() bool {
		return strings.Contains(c.run("status"), "Everything is uploaded.")
	})
}

func TestChangesOnOneDriveArrive(t *testing.T) {
	requireTools(t)
	t.Parallel()
	drive := newOneDrive(map[string]string{"edit.txt": "before", "rename.txt": "r", "Old/x.txt": "x"})
	c := newComputer(t, drive)
	c.start()
	if got := c.read("edit.txt"); got != "before" {
		t.Errorf("edit.txt = %q, want %q", got, "before")
	}
	c.stop(syscall.SIGTERM)
	if entries, err := os.ReadDir(c.path("")); err != nil || len(entries) != 0 {
		t.Errorf("after stopping, ~/OneDrive has %v (error %v), want it empty", entries, err)
	}

	drive.put("edit.txt", "after")
	drive.put("New/y.txt", "y")
	drive.rename("rename.txt", "renamed.txt")
	drive.remove("Old")

	c.start() // it refreshes at once, and then every minute
	entries, err := os.ReadDir(c.path(""))
	c.must(err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{"New", "edit.txt", "renamed.txt"}; !slices.Equal(names, want) {
		t.Errorf("~/OneDrive has %q, want %q", names, want)
	}
	if got := c.read("edit.txt"); got != "after" {
		t.Errorf("edit.txt = %q, want %q", got, "after")
	}
	if got := c.read("New/y.txt"); got != "y" {
		t.Errorf("New/y.txt = %q, want %q", got, "y")
	}
}

func TestConflictKeepsBothVersions(t *testing.T) {
	requireTools(t)
	t.Parallel()
	drive := newOneDrive(map[string]string{"notes.txt": "original"})
	c := newComputer(t, drive)
	c.start()
	if got := c.read("notes.txt"); got != "original" {
		t.Errorf("notes.txt = %q, want %q", got, "original")
	}

	drive.put("notes.txt", "from the phone")
	c.write("notes.txt", "from here")

	c.eventually("both versions to be on OneDrive", func() bool { return len(drive.files()) == 2 })
	for name, content := range drive.files() {
		switch {
		case name == "notes.txt" && content == "from the phone":
		case strings.HasPrefix(name, "notes (conflict ") && content == "from here":
		default:
			t.Errorf("OneDrive has %q with %q", name, content)
		}
	}
}

func TestLargeUploadContinuesAfterALostConnection(t *testing.T) {
	requireTools(t)
	t.Parallel()
	content := make([]byte, 25<<20) // three fragments
	random := rand.NewChaCha8([32]byte{})
	_, _ = random.Read(content)

	drive := newOneDrive(nil)
	drive.onFragment = func(n int) bool { return n != 2 }
	c := newComputer(t, drive)
	c.start()
	c.write("big.bin", string(content))

	c.eventually("the upload to finish", func() bool { return len(drive.files()) == 1 })
	if !bytes.Equal([]byte(drive.files()["big.bin"]), content) {
		t.Error("OneDrive has another content")
	}
	drive.mu.Lock()
	defer drive.mu.Unlock()
	if drive.sessionsStarted != 1 || drive.fragments != 4 {
		t.Errorf("uploads started = %d, fragments = %d; want 1 and 4: only the lost one again",
			drive.sessionsStarted, drive.fragments)
	}
}

func TestUnsentChangesSurviveARestart(t *testing.T) {
	requireTools(t)
	for name, signal := range map[string]syscall.Signal{"stopped": syscall.SIGTERM, "killed": syscall.SIGKILL} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			drive := newOneDrive(map[string]string{"notes.txt": "before"})
			c := newComputer(t, drive)
			c.start()
			c.read("notes.txt")

			c.network.setOffline(true)
			c.write("notes.txt", "after")
			c.write("new.txt", "new")
			c.stop(signal)
			if got := drive.files()["notes.txt"]; got != "before" {
				t.Fatalf("OneDrive has %q while offline", got)
			}

			c.network.setOffline(false)
			c.start()
			if got := c.read("notes.txt"); got != "after" {
				t.Errorf("notes.txt = %q, want %q", got, "after")
			}
			c.waitFor(drive, map[string]string{"notes.txt": "after", "new.txt": "new"})
		})
	}
}
