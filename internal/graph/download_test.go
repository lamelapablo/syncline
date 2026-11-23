package graph

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, blob.URL+"/blob", http.StatusFound)
	})

	var buf bytes.Buffer
	if _, err := c.Download(context.Background(), "id", &buf); err == nil {
		t.Error("Download() error = nil, want an error when the download host fails")
	}
	if buf.Len() != 0 {
		t.Errorf("Download() wrote %q from an error response, want nothing", buf.String())
	}
}
