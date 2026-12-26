package state

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// SQLite lets waiting writers retry now and then instead of queuing them, so a
// busy one could keep the others out until they gave up.
func TestWritersTakeTurns(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	stop, stopped := make(chan struct{}), make(chan struct{})
	started := make(chan struct{}, 1)
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := s.InTx(ctx, func(*Store) error {
				select {
				case started <- struct{}{}:
				default:
				}
				time.Sleep(20 * time.Millisecond)
				return nil
			}); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	<-started
	begin := time.Now()
	for range 5 {
		if err := s.InTx(ctx, func(tx *Store) error { return tx.SetDeltaLink(ctx, "a") }); err != nil {
			t.Error(err)
		}
		if err := s.SetDeltaLink(ctx, "b"); err != nil { // outside a transaction
			t.Error(err)
		}
	}
	took := time.Since(begin)
	close(stop)
	<-stopped
	if took > 2*time.Second {
		t.Errorf("10 writes took %v next to a busy writer, want each to wait about one turn", took)
	}
}

func TestWaitingWriterCanBeCanceled(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	err = s.InTx(ctx, func(*Store) error {
		short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		begin := time.Now()
		if err := s.SetDeltaLink(short, "x"); err == nil {
			t.Error("SetDeltaLink() error = nil, want the context's")
		}
		if took := time.Since(begin); took > time.Second {
			t.Errorf("gave up after %v, want it soon after the context ended", took)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}
