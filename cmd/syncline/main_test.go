package main

import (
	"context"
	"os/signal"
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
