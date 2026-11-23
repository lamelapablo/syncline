package graph

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestListChildrenPaths(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		wantPath string // escaped request path
	}{
		{"empty path is the root", "", "/me/drive/root/children"},
		{"slash is the root", "/", "/me/drive/root/children"},
		{"folder", "Documents", "/me/drive/root:/Documents:/children"},
		{"surrounding slashes are ignored", "/Documents/", "/me/drive/root:/Documents:/children"},
		{"nested folder with a space", "Documents/Sub folder", "/me/drive/root:/Documents/Sub%20folder:/children"},
		{"special characters are escaped", "Música #1", "/me/drive/root:/M%C3%BAsica%20%231:/children"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.EscapedPath(); got != tt.wantPath {
					t.Errorf("request path = %s, want %s", got, tt.wantPath)
				}
				writeJSON(t, w, http.StatusOK, map[string]any{"value": []any{}})
			})

			if _, err := c.ListChildren(context.Background(), tt.path); err != nil {
				t.Fatalf("ListChildren() error = %v", err)
			}
		})
	}
}

func TestListChildrenDecodesItems(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{
			"value": []any{
				map[string]any{
					"id":                   "folder-id",
					"name":                 "Documents",
					"size":                 2048,
					"lastModifiedDateTime": "2026-11-20T14:03:00Z",
					"folder":               map[string]any{"childCount": 3},
				},
				map[string]any{
					"id":                   "file-id",
					"name":                 "notes.txt",
					"size":                 1234,
					"lastModifiedDateTime": "2026-11-21T09:10:00Z",
					"file":                 map[string]any{"mimeType": "text/plain"},
				},
			},
		})
	})

	got, err := c.ListChildren(context.Background(), "/")
	if err != nil {
		t.Fatalf("ListChildren() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d items, want 2", len(got))
	}

	folder, file := got[0], got[1]
	if !folder.IsFolder() || folder.Folder.ChildCount != 3 || folder.Name != "Documents" {
		t.Errorf("folder = %+v, want folder Documents with 3 children", folder)
	}
	if file.IsFolder() || file.File == nil || file.File.MimeType != "text/plain" {
		t.Errorf("file = %+v, want a text/plain file", file)
	}
	if file.Size != 1234 {
		t.Errorf("file size = %d, want 1234", file.Size)
	}
	wantTime := time.Date(2026, 11, 21, 9, 10, 0, 0, time.UTC)
	if !file.LastModified.Equal(wantTime) {
		t.Errorf("file LastModified = %v, want %v", file.LastModified, wantTime)
	}
}

func TestListChildrenFollowsPages(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("%s: Authorization = %q, want the token on every page", r.URL.Path, got)
		}
		switch r.URL.Path {
		case "/me/drive/root/children":
			writeJSON(t, w, http.StatusOK, map[string]any{
				"value":           []any{map[string]any{"name": "a.txt"}},
				"@odata.nextLink": "http://" + r.Host + "/next-page?$skiptoken=xyz",
			})
		case "/next-page":
			if got := r.URL.Query().Get("$skiptoken"); got != "xyz" {
				t.Errorf("$skiptoken = %q, want xyz", got)
			}
			writeJSON(t, w, http.StatusOK, map[string]any{
				"value": []any{map[string]any{"name": "b.txt"}},
			})
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
	})

	got, err := c.ListChildren(context.Background(), "")
	if err != nil {
		t.Fatalf("ListChildren() error = %v", err)
	}
	if len(got) != 2 || got[0].Name != "a.txt" || got[1].Name != "b.txt" {
		t.Errorf("ListChildren() = %+v, want a.txt and b.txt", got)
	}
}

func TestListChildrenRefusesForeignNextLink(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{
			"value":           []any{},
			"@odata.nextLink": "https://attacker.example/steal",
		})
	})

	// Following it would send our access token to another host.
	if _, err := c.ListChildren(context.Background(), ""); err == nil {
		t.Error("ListChildren() error = nil, want an error for a next link on another host")
	}
}

func TestListChildrenNotFound(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"code": "itemNotFound", "message": "The resource could not be found."},
		})
	})

	_, err := c.ListChildren(context.Background(), "Nope")

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Errorf("ListChildren() error = %v, want *APIError with status 404", err)
	}
}
