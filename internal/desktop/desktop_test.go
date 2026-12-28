package desktop

import (
	"context"
	"slices"
	"testing"
)

func TestFolderChanged(t *testing.T) {
	var got []string
	k := &Notifier{Busctl: func(_ context.Context, args ...string) error {
		got = args
		return nil
	}}
	if err := k.FolderChanged(context.Background(), "/home/ada/OneDrive/Año #1/100%"); err != nil {
		t.Fatal(err)
	}
	want := []string{"emit", "/", "org.kde.KDirNotify", "FilesAdded", "s", "file:///home/ada/OneDrive/A%C3%B1o%20%231/100%25"}
	if !slices.Equal(got, want) {
		t.Errorf("busctl arguments =\n%q, want\n%q", got, want)
	}
}

func TestConflict(t *testing.T) {
	var got []string
	k := &Notifier{Busctl: func(_ context.Context, args ...string) error {
		got = args
		return nil
	}}
	if err := k.Conflict(context.Background(), "R&D <1>.txt", "R&D <1> (conflict 2026-12-26).txt"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"call", "org.freedesktop.Notifications", "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
		"Notify", "susssasa{sv}i", "Syncline", "0", "dialog-warning",
		"Conflict in R&D <1>.txt",
		// Only the body may contain markup, so only there is it escaped.
		"OneDrive has a different version, so both were kept. Yours is “R&amp;D &lt;1&gt; (conflict 2026-12-26).txt”.",
		"0", "0", "10000",
	}
	if !slices.Equal(got, want) {
		t.Errorf("busctl arguments =\n%q, want\n%q", got, want)
	}
}

func TestNotice(t *testing.T) {
	var got []string
	k := &Notifier{Busctl: func(_ context.Context, args ...string) error {
		got = args
		return nil
	}}
	if err := k.Notice(context.Background(), "Freed 3 B", "<a> & b"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"call", "org.freedesktop.Notifications", "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
		"Notify", "susssasa{sv}i", "Syncline", "0", "folder-cloud", "Freed 3 B", "&lt;a&gt; &amp; b", "0", "0", "10000",
	}
	if !slices.Equal(got, want) {
		t.Errorf("busctl arguments =\n%q, want\n%q", got, want)
	}
}
