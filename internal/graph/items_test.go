package graph

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"
)

// checkRequest fails the test unless r is an authenticated request with the
// given method and escaped path, and a JSON body equal to wantBody.
func checkRequest(t *testing.T, r *http.Request, method, path string, wantBody map[string]any) {
	t.Helper()
	if r.Method != method || r.URL.EscapedPath() != path {
		t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.EscapedPath(), method, path)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
		t.Errorf("Authorization = %q, want the token", got)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Errorf("decoding request body: %v", err)
	}
	if !reflect.DeepEqual(body, wantBody) {
		t.Errorf("body = %v, want %v", body, wantBody)
	}
}

func TestCreateFolder(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkRequest(t, r, http.MethodPost, "/me/drive/items/DIR%211/children", map[string]any{
			"name":                              "Año #1",
			"folder":                            map[string]any{},
			"@microsoft.graph.conflictBehavior": "fail",
		})
		writeJSON(t, w, http.StatusCreated, map[string]any{
			"id": "new-id", "name": "Año #1", "folder": map[string]any{"childCount": 0},
		})
	})

	got, err := c.CreateFolder(context.Background(), "DIR!1", "Año #1")
	if err != nil {
		t.Fatalf("CreateFolder() error = %v", err)
	}
	if got.ID != "new-id" || !got.IsFolder() {
		t.Errorf("CreateFolder() = %+v, want the new folder", got)
	}
}

func TestCreateFolderNameTaken(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusConflict, map[string]any{
			"error": map[string]any{"code": "nameAlreadyExists", "message": "Name already exists."},
		})
	})

	_, err := c.CreateFolder(context.Background(), "dir", "taken")

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Errorf("CreateFolder() error = %v, want *APIError with status 409", err)
	}
}

func TestMove(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkRequest(t, r, http.MethodPatch, "/me/drive/items/ABC%21123", map[string]any{
			"name":            "new.txt",
			"parentReference": map[string]any{"id": "DIR!2"},
		})
		writeJSON(t, w, http.StatusOK, map[string]any{
			"id": "ABC!123", "name": "new.txt", "parentReference": map[string]any{"id": "DIR!2"},
		})
	})

	got, err := c.Move(context.Background(), "ABC!123", "DIR!2", "new.txt")
	if err != nil {
		t.Fatalf("Move() error = %v", err)
	}
	if got.Name != "new.txt" || got.ParentReference == nil || got.ParentReference.ID != "DIR!2" {
		t.Errorf("Move() = %+v, want the item under its new name and parent", got)
	}
}

func TestDelete(t *testing.T) {
	tests := []struct {
		name string
		cTag string // also the If-Match header we expect
	}{
		{"any version", ""},
		{"only the known version", `"c:{ABC},3"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || r.URL.EscapedPath() != "/me/drive/items/ABC%21123" {
					t.Errorf("request = %s %s, want DELETE of the item", r.Method, r.URL.EscapedPath())
				}
				if got := r.Header.Get("If-Match"); got != tt.cTag {
					t.Errorf("If-Match = %q, want %q", got, tt.cTag)
				}
				w.WriteHeader(http.StatusNoContent)
			})

			if err := c.Delete(context.Background(), "ABC!123", tt.cTag); err != nil {
				t.Errorf("Delete() error = %v", err)
			}
		})
	}
}

func TestDeleteChangedItem(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPreconditionFailed)
	})

	err := c.Delete(context.Background(), "id", "old-tag")

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("Delete() error = %v, want *APIError with status 412", err)
	}
}

func TestItem(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.EscapedPath() != "/me/drive/items/ABC%21123" {
			t.Errorf("request = %s %s, want GET of the item", r.Method, r.URL.EscapedPath())
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"id": "ABC!123", "cTag": "tag-2"})
	})

	got, err := c.Item(context.Background(), "ABC!123")
	if err != nil || got.ID != "ABC!123" || got.CTag != "tag-2" {
		t.Errorf("Item() = %+v, %v; want the item with its cTag", got, err)
	}
}

func TestSetModTime(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("If-Match"); got != "tag-1" {
			t.Errorf("If-Match = %q, want the version just uploaded", got)
		}
		checkRequest(t, r, http.MethodPatch, "/me/drive/items/ABC%21123", map[string]any{
			"fileSystemInfo": map[string]any{"lastModifiedDateTime": "2026-12-26T13:00:00.5Z"},
		})
		writeJSON(t, w, http.StatusOK, map[string]any{"id": "ABC!123", "cTag": "tag-2"})
	})
	date := time.Date(2026, 12, 26, 10, 0, 0, 5e8, time.FixedZone("ART", -3*60*60))
	got, err := c.SetModTime(context.Background(), "ABC!123", "tag-1", date)
	if err != nil || got.CTag != "tag-2" {
		t.Errorf("SetModTime() = %+v, %v; want the updated item", got, err)
	}
}
