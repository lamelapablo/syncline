package graph

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// sessionServer stands in for the host that receives the fragments. It fails
// the test if a request carries an access token.
type sessionServer struct {
	t        *testing.T
	size     int
	received []byte
	requests []string
	// fail, if set, is asked before each fragment is stored. A status other
	// than 0 is the answer; keep says whether the bytes are stored anyway.
	fail func(n int) (status int, keep bool)
	puts int
}

func (s *sessionServer) start() string {
	srv := httptest.NewServer(s)
	s.t.Cleanup(srv.Close)
	return srv.URL + "/upload?sig=1"
}

func (s *sessionServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		s.t.Error("the upload host received the access token")
	}
	s.requests = append(s.requests, r.Method+" "+r.Header.Get("Content-Range"))
	next := func(status int) {
		writeJSON(s.t, w, status, map[string]any{"nextExpectedRanges": []string{fmt.Sprintf("%d-", len(s.received))}})
	}
	if r.Method == http.MethodGet {
		next(http.StatusOK)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.t.Error(err)
	}
	s.puts++
	if s.fail != nil {
		if status, keep := s.fail(s.puts); status != 0 {
			if keep {
				s.received = append(s.received, body...)
			}
			w.WriteHeader(status)
			return
		}
	}
	want := fmt.Sprintf("bytes %d-%d/%d", len(s.received), len(s.received)+len(body)-1, s.size)
	if got := r.Header.Get("Content-Range"); got != want {
		s.t.Errorf("Content-Range = %q, want %q", got, want)
	}
	s.received = append(s.received, body...)
	if len(s.received) < s.size {
		if len(body)%(320<<10) != 0 {
			s.t.Errorf("fragment of %d bytes, want a multiple of 320 KiB", len(body))
		}
		next(http.StatusAccepted)
		return
	}
	writeJSON(s.t, w, http.StatusCreated, map[string]any{"id": "new-id", "cTag": "tag"})
}

// pattern returns n bytes in which every position can be told apart from its
// neighbours, so a misplaced fragment is noticed.
func pattern(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i ^ i>>8 ^ i>>16)
	}
	return data
}

func sessionClient() *Client {
	return &Client{RetryDelay: time.Millisecond}
}

func TestStartSession(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/me/drive/items/DIR%211:/a%20b.iso:/createUploadSession":
			checkRequest(t, r, http.MethodPost, r.URL.EscapedPath(), map[string]any{
				"item": map[string]any{"@microsoft.graph.conflictBehavior": "fail"},
			})
			writeJSON(t, w, http.StatusOK, map[string]any{"uploadUrl": "https://up.example/new"})
		case "/me/drive/items/ABC%21123/createUploadSession":
			checkRequest(t, r, http.MethodPost, r.URL.EscapedPath(), map[string]any{
				"item": map[string]any{"@microsoft.graph.conflictBehavior": "replace"},
			})
			writeJSON(t, w, http.StatusOK, map[string]any{"uploadUrl": "https://up.example/replace"})
		default:
			t.Errorf("unexpected path %s", r.URL.EscapedPath())
		}
	})
	if got, err := c.StartCreate(context.Background(), "DIR!1", "a b.iso"); err != nil || got != "https://up.example/new" {
		t.Errorf("StartCreate() = %q, %v", got, err)
	}
	if got, err := c.StartReplace(context.Background(), "ABC!123"); err != nil || got != "https://up.example/replace" {
		t.Errorf("StartReplace() = %q, %v", got, err)
	}
}

func TestSendSession(t *testing.T) {
	const size = 2*fragmentSize + 12345
	data := pattern(size)
	tests := []struct {
		name string
		fail func(n int) (int, bool)
	}{
		{"no trouble", nil},
		{"a fragment is lost", func(n int) (int, bool) {
			if n == 2 {
				return http.StatusServiceUnavailable, false
			}
			return 0, false
		}},
		{"a fragment arrives but its answer is lost", func(n int) (int, bool) {
			if n == 2 {
				return http.StatusBadGateway, true
			}
			return 0, false
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := &sessionServer{t: t, size: size, fail: tt.fail}
			var sent []int64
			var lasts []bool
			item, err := sessionClient().SendSession(context.Background(), srv.start(), bytes.NewReader(data), size,
				func(n int64, last bool) error {
					sent, lasts = append(sent, n), append(lasts, last)
					return nil
				})
			if err != nil {
				t.Fatalf("SendSession() error = %v; requests %v", err, srv.requests)
			}
			if item.ID != "new-id" || !bytes.Equal(srv.received, data) {
				t.Errorf("item = %+v and %d bytes received, want the whole content intact", item, len(srv.received))
			}
			if !lasts[len(lasts)-1] || lasts[0] {
				t.Errorf("last = %v, want only the end marked", lasts)
			}
			if sent[0] != 0 || sent[len(sent)-1] != 2*fragmentSize || !slices.IsSorted(sent) {
				t.Errorf("sent = %v, want what had arrived before each fragment", sent)
			}
		})
	}
}

func TestSendSessionResumesLater(t *testing.T) {
	const size = 2*fragmentSize + 1
	data := pattern(size)
	srv := &sessionServer{t: t, size: size}
	srv.fail = func(n int) (int, bool) {
		if n > 1 {
			return http.StatusServiceUnavailable, false
		}
		return 0, false
	}
	uploadURL := srv.start()
	ok := func(int64, bool) error { return nil }

	_, err := sessionClient().SendSession(context.Background(), uploadURL, bytes.NewReader(data), size, ok)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("SendSession() error = %v, want it to give up with status 503", err)
	}

	srv.fail, srv.puts = nil, 0
	if _, err := sessionClient().SendSession(context.Background(), uploadURL, bytes.NewReader(data), size, ok); err != nil {
		t.Fatalf("second SendSession() error = %v", err)
	}
	if srv.puts != 2 || !bytes.Equal(srv.received, data) {
		t.Errorf("%d fragments sent the second time, want the 2 missing ones and the content intact", srv.puts)
	}
}

func TestSendSessionStops(t *testing.T) {
	const size = 2 * fragmentSize
	stop := errors.New("changed meanwhile")
	srv := &sessionServer{t: t, size: size}
	_, err := sessionClient().SendSession(context.Background(), srv.start(), bytes.NewReader(pattern(size)), size,
		func(_ int64, last bool) error {
			if last {
				return stop
			}
			return nil
		})
	if !errors.Is(err, stop) || len(srv.received) != fragmentSize {
		t.Errorf("error = %v with %d bytes received, want it stopped before the last fragment", err, len(srv.received))
	}
}

func TestSendSessionFinalErrors(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		check  func(error) bool
	}{
		{"expired", http.StatusNotFound, func(err error) bool { return errors.Is(err, ErrSessionExpired) }},
		{"name taken", http.StatusConflict, func(err error) bool {
			var apiErr *APIError
			return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := &sessionServer{t: t, size: 10, fail: func(int) (int, bool) { return tt.status, false }}
			_, err := sessionClient().SendSession(context.Background(), srv.start(), bytes.NewReader(pattern(10)), 10,
				func(int64, bool) error { return nil })
			if !tt.check(err) || srv.puts != 1 {
				t.Errorf("error = %v after %d attempts, want status %d reported without retrying", err, srv.puts, tt.status)
			}
		})
	}
}

func TestCancelSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.Header.Get("Authorization") != "" {
			t.Errorf("request = %s with Authorization %q, want a DELETE without it", r.Method, r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := sessionClient().CancelSession(context.Background(), srv.URL); err != nil {
		t.Errorf("CancelSession() error = %v", err)
	}
}

// Errors end up in the log, and whoever has the upload URL can use it.
func TestSendSessionErrorsHideTheURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // so that connecting fails

	c := &Client{HTTPClient: http.DefaultClient, RetryDelay: time.Millisecond}
	_, err := c.SendSession(t.Context(), srv.URL+"/secret", strings.NewReader("content"), 7,
		func(int64, bool) error { return nil })
	if err == nil {
		t.Fatal("got no error without a server")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("the error has the upload URL: %v", err)
	}
}
