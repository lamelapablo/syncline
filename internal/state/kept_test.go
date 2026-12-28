package state

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestKept(t *testing.T) {
	type step struct {
		id   string
		keep bool
	}
	for _, tt := range []struct {
		name  string
		steps []step
		want  string // the files kept
	}{
		{"nothing", nil, ""},
		{"a file", []step{{"a", true}}, "a"},
		{"a folder", []step{{"docs", true}}, "a b"},
		{"everything", []step{{"root", true}}, "a b c"},
		{"all but a file", []step{{"docs", true}, {"b", false}}, "a"},
		{"all but a folder", []step{{"root", true}, {"docs", false}}, "c"},
		{"a file in an excluded folder", []step{{"root", true}, {"docs", false}, {"b", true}}, "b c"},
		{"the folder decides again", []step{{"docs", true}, {"b", false}, {"docs", true}}, "a b"},
		{"undone from above", []step{{"b", true}, {"c", true}, {"root", false}}, ""},
		{"undone", []step{{"docs", true}, {"docs", false}}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			for _, it := range []Item{
				{ID: "root", IsFolder: true},
				{ID: "docs", ParentID: "root", Name: "Docs", IsFolder: true},
				{ID: "sub", ParentID: "docs", Name: "Sub", IsFolder: true},
				{ID: "a", ParentID: "docs", Name: "a"},
				{ID: "b", ParentID: "sub", Name: "b"},
				{ID: "c", ParentID: "root", Name: "c"},
			} {
				if err := s.PutItem(ctx, it); err != nil {
					t.Fatal(err)
				}
			}
			for _, st := range tt.steps {
				if err := s.SetKept(ctx, st.id, st.keep); err != nil {
					t.Fatal(err)
				}
				if got, err := s.Kept(ctx, st.id); err != nil || got != st.keep {
					t.Errorf("Kept(%s) = %v, %v; want %v", st.id, got, err, st.keep)
				}
			}
			files, err := s.KeptFiles(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, it := range files {
				ids = append(ids, it.ID)
				if kept, err := s.Kept(ctx, it.ID); !kept || err != nil {
					t.Errorf("Kept(%s) = %v, %v; want true like KeptFiles", it.ID, kept, err)
				}
			}
			slices.Sort(ids)
			if got := strings.Join(ids, " "); got != tt.want {
				t.Errorf("KeptFiles() = %q, want %q", got, tt.want)
			}
		})
	}
}

// OneDrive gives a new file its ID when it is uploaded.
func TestMoveKept(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.SetKept(ctx, "local-1", true); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveKept(ctx, "local-1", "real"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"local-1": false, "real": true} {
		if got, err := s.Kept(ctx, id); err != nil || got != want {
			t.Errorf("Kept(%s) = %v, %v; want %v", id, got, err, want)
		}
	}
}
