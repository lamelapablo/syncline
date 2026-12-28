// Package e2e tests the real syncline program from the outside, as a user would:
// it runs its commands and works with the files in ~/OneDrive. Only Microsoft's
// services are fake. See docs/testing.md.
package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"
)

// program is the path of the syncline that TestMain built.
var program string

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "syncline-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	program = filepath.Join(dir, "syncline")
	args := []string{"build", "-buildvcs=false", "-o", program}
	if raceDetector() {
		args = append(args, "-race")
	}
	if out, err := exec.Command("go", append(args, "../cmd/syncline")...).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building syncline: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

// raceDetector reports whether the tests run with -race, to build the program
// with it too.
func raceDetector() bool {
	info, _ := debug.ReadBuildInfo()
	if info == nil {
		return false
	}
	for _, s := range info.Settings {
		if s.Key == "-race" {
			return s.Value == "true"
		}
	}
	return false
}

// readSources makes "go test" run the tests again when the program changed. Go
// repeats the last result if nothing that the test read is different, and it
// does not see what the build in TestMain reads.
func readSources(t *testing.T) {
	t.Helper()
	for _, name := range []string{"../go.mod", "../go.sum"} {
		if _, err := os.Stat(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"../cmd", "../internal"} {
		err := filepath.WalkDir(dir, func(_ string, _ fs.DirEntry, err error) error { return err })
		if err != nil {
			t.Fatal(err)
		}
	}
}

// stopWithTests makes the system stop a program if the tests end before they
// can do it, such as when they run out of time.
func stopWithTests(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}

// patience is how long a test waits for something before it fails.
const patience = 30 * time.Second

// computer is a user's computer, with its own home folder, D-Bus and network.
type computer struct {
	t       *testing.T
	home    string
	bus     string
	network *network
	mount   *exec.Cmd // the running "syncline mount", or nil
}

// newComputer returns a computer that is signed in to drive.
func newComputer(t *testing.T, drive *oneDrive) *computer {
	t.Helper()
	readSources(t)
	c := &computer{t: t, home: t.TempDir(), network: newNetwork(t, drive)}
	c.bus = startBus(t)
	c.signIn(time.Now().Add(time.Hour))
	t.Cleanup(func() {
		if c.mount != nil {
			c.stop(syscall.SIGTERM)
		}
		// Not there unless something went wrong.
		_ = exec.Command("fusermount3", "-uzq", c.path("")).Run()
		if t.Failed() {
			t.Logf("log of syncline:\n%s", c.log())
		}
		if strings.Contains(c.log(), "DATA RACE") {
			t.Errorf("data race:\n%s", c.log())
		}
		for _, secret := range []string{accessToken, refreshToken, uploadHost} {
			if strings.Contains(c.log(), secret) {
				t.Errorf("the log has %q, which is secret", secret)
			}
		}
		drive.checkProblems(t)
	})
	return c
}

func (c *computer) tokenPath() string { return filepath.Join(c.home, ".config/syncline/token.json") }

// signIn saves a token as "syncline login" does.
func (c *computer) signIn(expires time.Time) {
	c.t.Helper()
	token, err := json.Marshal(map[string]any{
		"access_token": accessToken, "refresh_token": refreshToken, "expires_at": expires,
	})
	if err != nil {
		c.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(c.tokenPath()), 0o700); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(c.tokenPath(), token, 0o600); err != nil {
		c.t.Fatal(err)
	}
}

// command prepares syncline with the given arguments. It inherits only PATH from
// the environment, so it cannot find the real user's files or service.
func (c *computer) command(args ...string) *exec.Cmd {
	cmd := exec.Command(program, args...)
	cmd.Env = append(c.network.env(),
		"HOME="+c.home, "PATH="+os.Getenv("PATH"), "DBUS_SESSION_BUS_ADDRESS="+c.bus)
	return cmd
}

// run runs a command until it ends and returns what it printed.
func (c *computer) run(args ...string) string {
	c.t.Helper()
	out, err := c.command(args...).CombinedOutput()
	if err != nil {
		c.t.Fatalf("syncline %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func (c *computer) logPath() string { return filepath.Join(c.home, "log") }

// log returns what "syncline mount" printed so far.
func (c *computer) log() string {
	data, _ := os.ReadFile(c.logPath())
	return string(data)
}

// start runs "syncline mount" and waits until ~/OneDrive is there.
func (c *computer) start() {
	c.t.Helper()
	log, err := os.OpenFile(c.logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = log.Close() }() // the program has its own copy
	before := strings.Count(c.log(), "OneDrive is mounted on")
	cmd := c.command("mount")
	cmd.Stdout, cmd.Stderr = log, log
	stopWithTests(cmd)
	if err := cmd.Start(); err != nil {
		c.t.Fatal(err)
	}
	c.mount = cmd
	c.eventually("OneDrive to be mounted", func() bool {
		return strings.Count(c.log(), "OneDrive is mounted on") > before
	})
}

// stop sends a signal to "syncline mount" and waits until it ends.
func (c *computer) stop(signal syscall.Signal) {
	c.t.Helper()
	cmd := c.mount
	c.mount = nil
	if err := cmd.Process.Signal(signal); err != nil {
		c.t.Errorf("stopping syncline: %v", err)
	}
	stuck := time.AfterFunc(45*time.Second, func() { _ = cmd.Process.Kill() })
	defer stuck.Stop()
	if err := cmd.Wait(); err != nil && signal != syscall.SIGKILL {
		c.t.Errorf("syncline mount: %v", err)
	}
}

// path returns the path of a file in ~/OneDrive.
func (c *computer) path(name string) string { return filepath.Join(c.home, "OneDrive", name) }

func (c *computer) read(name string) string {
	c.t.Helper()
	data, err := os.ReadFile(c.path(name))
	if err != nil {
		c.t.Fatal(err)
	}
	return string(data)
}

func (c *computer) write(name, content string) {
	c.t.Helper()
	c.must(os.WriteFile(c.path(name), []byte(content), 0o644))
}

func (c *computer) must(err error) {
	c.t.Helper()
	if err != nil {
		c.t.Fatal(err)
	}
}

// eventually waits until something is true.
func (c *computer) eventually(what string, ok func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(patience); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("gave up waiting for %s", what)
		}
	}
}

// startBus runs a private D-Bus, so the tests never touch the user's.
func startBus(t *testing.T) (address string) {
	t.Helper()
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address=1",
		"--address=unix:dir="+t.TempDir())
	stopWithTests(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait() // reports the kill
	})
	line, err := bufio.NewReader(out).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	return string(bytes.TrimSpace(line))
}

// requireTools skips the test where OneDrive cannot be mounted.
func requireTools(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("needs /dev/fuse")
	}
	for _, tool := range []string{"fusermount3", "dbus-daemon"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs " + tool)
		}
	}
}
