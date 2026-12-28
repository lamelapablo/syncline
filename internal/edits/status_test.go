package edits

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestStatus(t *testing.T) {
	f := newFixture(t)
	check := func(when string, want Status) {
		t.Helper()
		got, err := f.up.Status(ctx)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Status() = %+v, %v; want %+v", when, got, err, want)
		}
	}
	check("at rest", Status{})

	f.create(t, "docs", "new.iso", big)
	f.create(t, "docs", "b.txt", "x")
	f.create(t, "docs", "a.txt", "x")
	f.create(t, "docs", ".new.iso.swp", "x") // never uploaded, so not waiting
	check("before uploading", Status{Waiting: []string{"a.txt", "b.txt", "new.iso"}})

	uploading := Transfer{Name: "new.iso", Size: int64(len(big))}
	f.drive.onFragment = func(n int) error {
		switch n {
		case 1:
			check("at the start", Status{Uploading: []Transfer{uploading}, Waiting: []string{"a.txt", "b.txt"}})
		case 4:
			uploading.Done = 12 // three fragments of 4 bytes
			check("in the middle", Status{Uploading: []Transfer{uploading}, Waiting: []string{"a.txt", "b.txt"}})
			return errors.New("offline")
		}
		return nil
	}
	f.now = f.now.Add(3 * time.Second)
	if err := f.up.Push(ctx, Large); err == nil {
		t.Fatal("Push() error = nil, want the failure")
	}
	check("after a failure", Status{Waiting: []string{"a.txt", "b.txt", "new.iso"}})

	f.push(t)
	check("at the end", Status{})
}
