package state

import (
	"context"
	"slices"
	"testing"
	"time"
)

// t0 is an arbitrary moment for tests to count from.
var t0 = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

// pendingAt returns the uploads due at the given time, failing the test on
// error.
func pendingAt(t *testing.T, s *Store, at time.Time) []Pending {
	t.Helper()
	got, err := s.PendingUploads(context.Background(), at)
	if err != nil {
		t.Fatalf("PendingUploads() error = %v", err)
	}
	return got
}

func markPending(t *testing.T, s *Store, id, baseCTag string, at time.Time) {
	t.Helper()
	if err := s.MarkPending(context.Background(), id, baseCTag, at); err != nil {
		t.Fatalf("MarkPending(%q) error = %v", id, err)
	}
}

func TestPendingUploadsOldestFirstUpToCutoff(t *testing.T) {
	s, _ := openTestStore(t)
	markPending(t, s, "late", "tag", t0.Add(3*time.Second))
	markPending(t, s, "second", "tag", t0.Add(2*time.Second))
	markPending(t, s, "first", "tag", t0)

	var ids []string
	for _, p := range pendingAt(t, s, t0.Add(2*time.Second)) {
		ids = append(ids, p.ItemID)
	}
	if want := []string{"first", "second"}; !slices.Equal(ids, want) {
		t.Errorf("PendingUploads() = %v, want %v", ids, want)
	}
}

func TestMarkPendingAgainKeepsBaseCTag(t *testing.T) {
	s, _ := openTestStore(t)
	markPending(t, s, "a", "tag-1", t0)
	first := pendingAt(t, s, t0)[0]

	later := t0.Add(time.Minute)
	markPending(t, s, "a", "tag-2", later)

	if got := pendingAt(t, s, t0); len(got) != 0 {
		t.Errorf("PendingUploads() = %+v, want the new change to restart the wait", got)
	}
	got := pendingAt(t, s, later)
	if len(got) != 1 {
		t.Fatalf("PendingUploads() = %+v, want one entry", got)
	}
	// The base is the version the first edit started from. Moving it would
	// hide a conflict.
	if got[0].BaseCTag != "tag-1" {
		t.Errorf("BaseCTag = %q, want tag-1", got[0].BaseCTag)
	}
	if got[0].Revision == first.Revision {
		t.Errorf("Revision = %d for both changes, want it to differ", first.Revision)
	}
	if !got[0].ChangedAt.Equal(later) {
		t.Errorf("ChangedAt = %v, want %v", got[0].ChangedAt, later)
	}
}

func TestClearPending(t *testing.T) {
	s, _ := openTestStore(t)
	markPending(t, s, "a", "tag", t0)
	uploading := pendingAt(t, s, t0)[0]
	markPending(t, s, "a", "tag", t0) // saved again during the upload

	cleared, err := s.ClearPending(context.Background(), "a", uploading.Revision)
	if err != nil || cleared {
		t.Errorf("ClearPending(old revision) = %v, %v; want false, nil", cleared, err)
	}
	left := pendingAt(t, s, t0)
	if len(left) != 1 {
		t.Fatalf("PendingUploads() = %+v, want the newer change kept", left)
	}

	cleared, err = s.ClearPending(context.Background(), "a", left[0].Revision)
	if err != nil || !cleared {
		t.Errorf("ClearPending(current revision) = %v, %v; want true, nil", cleared, err)
	}
	if got := pendingAt(t, s, t0); len(got) != 0 {
		t.Errorf("PendingUploads() = %+v, want none", got)
	}
}

func TestPendingSurvivesReopenAndItemDeletion(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	putTree(t, s)
	id, err := s.RootID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	markPending(t, s, id, "tag", t0)
	// Deleted on OneDrive while the local change waits to be uploaded.
	if err := s.DeleteItem(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	if got := pendingAt(t, reopened, t0); len(got) != 1 || got[0].ItemID != id {
		t.Errorf("PendingUploads() after reopening = %+v, want the local change", got)
	}
}
