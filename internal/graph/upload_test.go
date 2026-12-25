package graph

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestUpload(t *testing.T) {
	tests := []struct {
		name      string
		upload    func(c *Client, r io.Reader, size int64) (DriveItem, error)
		content   string
		status    int
		wantPath  string // escaped request path
		wantQuery string // conflict behavior
	}{
		{
			name: "create",
			upload: func(c *Client, r io.Reader, size int64) (DriveItem, error) {
				return c.CreateFile(context.Background(), "DIR!1", "Año #1.txt", r, size)
			},
			content:   "hello",
			status:    http.StatusCreated,
			wantPath:  "/me/drive/items/DIR%211:/A%C3%B1o%20%231.txt:/content",
			wantQuery: "fail",
		},
		{
			name: "create an empty file",
			upload: func(c *Client, r io.Reader, size int64) (DriveItem, error) {
				return c.CreateFile(context.Background(), "dir", "empty", r, size)
			},
			status:    http.StatusCreated,
			wantPath:  "/me/drive/items/dir:/empty:/content",
			wantQuery: "fail",
		},
		{
			name: "replace",
			upload: func(c *Client, r io.Reader, size int64) (DriveItem, error) {
				return c.ReplaceFile(context.Background(), "ABC!123", r, size)
			},
			content:  "new content",
			status:   http.StatusOK,
			wantPath: "/me/drive/items/ABC%21123/content",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut {
					t.Errorf("method = %s, want PUT", r.Method)
				}
				if got := r.URL.EscapedPath(); got != tt.wantPath {
					t.Errorf("path = %s, want %s", got, tt.wantPath)
				}
				if got := r.URL.Query().Get("@microsoft.graph.conflictBehavior"); got != tt.wantQuery {
					t.Errorf("conflictBehavior = %q, want %q", got, tt.wantQuery)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
					t.Errorf("Authorization = %q, want the token", got)
				}
				if r.Header.Get("Content-Type") == "" {
					t.Error("no Content-Type, which Graph requires")
				}
				if want := int64(len(tt.content)); r.ContentLength != want {
					t.Errorf("Content-Length = %d, want %d", r.ContentLength, want)
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != tt.content {
					t.Errorf("body = %q, %v; want %q", body, err, tt.content)
				}
				writeJSON(t, w, tt.status, map[string]any{"id": "new-id", "cTag": "tag-2"})
			})

			// Hide the concrete type, so net/http cannot guess the size.
			r := struct{ io.Reader }{strings.NewReader(tt.content)}
			got, err := tt.upload(c, r, int64(len(tt.content)))
			if err != nil {
				t.Fatalf("upload error = %v", err)
			}
			if got.ID != "new-id" || got.CTag != "tag-2" {
				t.Errorf("item = %+v, want the ID and cTag from the response", got)
			}
		})
	}
}

func TestCreateFileNameTaken(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusConflict, map[string]any{
			"error": map[string]any{"code": "nameAlreadyExists", "message": "Name already exists."},
		})
	})

	_, err := c.CreateFile(context.Background(), "dir", "a.txt", strings.NewReader("x"), 1)

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Errorf("CreateFile() error = %v, want *APIError with status 409", err)
	}
}

func TestUploadRefusesLargeFiles(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("sent a request for a file over the limit")
	})

	_, err := c.ReplaceFile(context.Background(), "id", strings.NewReader(""), MaxSimpleUpload+1)
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("ReplaceFile() error = %v, want %v", err, ErrTooLarge)
	}
}

// closeRecorder is a reader that remembers whether it was closed.
type closeRecorder struct {
	io.Reader
	closed bool
}

func (c *closeRecorder) Close() error {
	c.closed = true
	return nil
}

func TestUploadLeavesReaderOpen(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		writeJSON(t, w, http.StatusOK, map[string]any{"id": "id"})
	})

	r := &closeRecorder{Reader: strings.NewReader("x")}
	if _, err := c.ReplaceFile(context.Background(), "id", r, 1); err != nil {
		t.Fatalf("ReplaceFile() error = %v", err)
	}
	if r.closed {
		t.Error("ReplaceFile() closed the caller's reader")
	}
}
