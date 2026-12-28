package main

import (
	"context"
	"os/signal"
	"runtime/debug"
	"syscall"
	"testing"
	"time"
)

// Closing the terminal sends SIGHUP. Without handling it, the program would
// die at once and leave a dead mount.
func TestStopSignals(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, stop := signal.NotifyContext(context.Background(), stopSignals()...)
			defer stop()
			if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				t.Error("the context was not canceled")
			}
		})
	}
}

func TestStopSignalsUnderNohup(t *testing.T) {
	signal.Ignore(syscall.SIGHUP) // as nohup leaves it
	defer signal.Reset(syscall.SIGHUP)
	for _, sig := range stopSignals() {
		if sig == syscall.SIGHUP {
			t.Error("SIGHUP stops the program, want it ignored under nohup")
		}
	}
}

func TestVersionOf(t *testing.T) {
	built := func(version string) *debug.BuildInfo { return &debug.BuildInfo{Main: debug.Module{Version: version}} }
	for _, tt := range []struct {
		linked string
		info   *debug.BuildInfo
		want   string
	}{
		{"v1.2.3", built("(devel)"), "v1.2.3"}, // a package, built without Git
		{"", built("v1.2.4-0.20261227-abc"), "v1.2.4-0.20261227-abc"},
		{"", built(""), "unknown"},
		{"", nil, "unknown"},
	} {
		if got := versionOf(tt.linked, tt.info); got != tt.want {
			t.Errorf("versionOf(%q, %v) = %q, want %q", tt.linked, tt.info, got, tt.want)
		}
	}
}
