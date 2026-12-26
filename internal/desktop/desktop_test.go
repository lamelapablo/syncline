package desktop

import (
	"context"
	"slices"
	"testing"
)

func TestFolderChanged(t *testing.T) {
	var got []string
	k := &KDE{Busctl: func(_ context.Context, args ...string) error {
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
