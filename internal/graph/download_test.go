package graph

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newBlobServer starts a server standing in for OneDrive's download host. It
// serves body and fails the test if a request carries an access token.
func newBlobServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); auth != "" {
			t.Errorf("download host received Authorization %q; the token must not leave Graph", auth)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDownloadFollowsRedirectWithoutToken(t *testing.T) {
	blob := newBlobServer(t, http.StatusOK, "hello, world")
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/me/drive/items/ABC%21123" {
			writeJSON(t, w, http.StatusOK, map[string]any{"id": "ABC!123"}) // without a download URL
			return
		}
		if got, want := r.URL.EscapedPath(), "/me/drive/items/ABC%21123/content"; got != want {
			t.Errorf("path = %s, want %s", got, want)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q, want the token on the Graph request", got)
		}
		http.Redirect(w, r, blob.URL+"/blob?sig=xyz", http.StatusFound)
	})

	var buf bytes.Buffer
	n, err := c.Download(context.Background(), "ABC!123", &buf)
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if buf.String() != "hello, world" || n != int64(len("hello, world")) {
		t.Errorf("Download() wrote %q (n = %d), want %q", buf.String(), n, "hello, world")
	}
}

func TestDownloadWithoutRedirect(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/content") {
			writeJSON(t, w, http.StatusOK, map[string]any{"id": "id"})
			return
		}
		_, _ = w.Write([]byte("direct"))
	})

	var buf bytes.Buffer
	if _, err := c.Download(context.Background(), "id", &buf); err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if buf.String() != "direct" {
		t.Errorf("Download() wrote %q, want %q", buf.String(), "direct")
	}
}

func TestDownloadNotFound(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"code": "itemNotFound", "message": "not found"},
		})
	})

	_, err := c.Download(context.Background(), "id", &bytes.Buffer{})

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Errorf("Download() error = %v, want *APIError with status 404", err)
	}
}

func TestDownloadHostError(t *testing.T) {
	blob := newBlobServer(t, http.StatusInternalServerError, "oops")
	c := downloadFrom(t, "", blob.URL)

	var buf bytes.Buffer
	if _, err := c.Download(context.Background(), "id", &buf); err == nil {
		t.Error("Download() error = nil, want an error when the download host fails")
	}
	if buf.Len() != 0 {
		t.Errorf("Download() wrote %q from an error response, want nothing", buf.String())
	}
}

// downloadFrom returns a client whose OneDrive has one file, with the given
// hash and at the given URL.
func downloadFrom(t *testing.T, hash, downloadURL string) *Client {
	t.Helper()
	return newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/me/drive/items/id" {
			t.Errorf("path = %s, want only the item to be read", r.URL.Path)
		}
		writeJSON(t, w, http.StatusOK, map[string]any{
			"id": "id", "file": map[string]any{"hashes": map[string]any{"quickXorHash": hash}},
			"@microsoft.graph.downloadUrl": downloadURL,
		})
	})
}

func TestDownloadChecksTheHash(t *testing.T) {
	const content = "J" // 0x4a, whose hash is in TestQuickXor
	const hash = "SgAAAAAAAAAAAAAAAQAAAAAAAAA="
	tests := []struct {
		name, hash, arrives string
		damaged             bool
	}{
		{"it matches", hash, content, false},
		{"another content", hash, "K", true},
		{"cut short", hash, "", true},
		{"OneDrive gives no hash", "", content, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := downloadFrom(t, tt.hash, newBlobServer(t, http.StatusOK, tt.arrives).URL)
			var buf bytes.Buffer
			_, err := c.Download(t.Context(), "id", &buf)

			var damaged *DamagedError
			if errors.As(err, &damaged) != tt.damaged || (err != nil) != tt.damaged {
				t.Errorf("Download() error = %v, want a DamagedError: %t", err, tt.damaged)
			}
			if tt.damaged && (damaged.Want != tt.hash || damaged.Got == tt.hash) {
				t.Errorf("hashes = %+v, want %s to be the one expected", damaged, tt.hash)
			}
			if buf.String() != tt.arrives {
				t.Errorf("Download() wrote %q, want %q", buf.String(), tt.arrives)
			}
		})
	}
}

// Whoever has the URL can download the file for a while, and errors are logged.
func TestDownloadErrorsHideTheURL(t *testing.T) {
	blob := newBlobServer(t, http.StatusOK, "")
	blob.Close() // so that connecting fails
	_, err := downloadFrom(t, "", blob.URL+"/secret").Download(t.Context(), "id", &bytes.Buffer{})
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("Download() error = %v, want one without the URL", err)
	}
}
