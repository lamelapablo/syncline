package graph

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeTokens is a TokenSource that returns a fixed token or error.
type fakeTokens struct {
	token string
	err   error
}

func (f fakeTokens) AccessToken(ctx context.Context) (string, error) {
	return f.token, f.err
}

// newTestClient returns a Client that sends requests to a local test server
// running handler, authenticated with the token "test-token".
func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &Client{
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
		Tokens:     fakeTokens{token: "test-token"},
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encoding response: %v", err)
	}
}

func TestMe(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/me" {
			t.Errorf("path = %s, want /me", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q, want %q", got, "Bearer test-token")
		}
		writeJSON(t, w, http.StatusOK, map[string]any{
			"id":                "1234",
			"displayName":       "Ada Lovelace",
			"userPrincipalName": "ada@example.com",
			"mail":              nil,
		})
	})

	got, err := c.Me(context.Background())
	if err != nil {
		t.Fatalf("Me() error = %v", err)
	}

	want := User{ID: "1234", DisplayName: "Ada Lovelace", UserPrincipalName: "ada@example.com"}
	if got != want {
		t.Errorf("Me() = %+v\nwant %+v", got, want)
	}
}

func TestMeAPIError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusUnauthorized, map[string]any{
			"error": map[string]any{
				"code":    "InvalidAuthenticationToken",
				"message": "Access token has expired or is not yet valid.",
			},
		})
	})

	_, err := c.Me(context.Background())

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("Me() error = %v, want an *APIError", err)
	}
	if apiErr.StatusCode != http.StatusUnauthorized || apiErr.Code != "InvalidAuthenticationToken" {
		t.Errorf("APIError = %+v, want status 401 and code InvalidAuthenticationToken", apiErr)
	}
	if !strings.Contains(err.Error(), "Access token has expired") {
		t.Errorf("error = %q, want it to include Graph's message", err)
	}
}

func TestMeNonJSONError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	})

	_, err := c.Me(context.Background())

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadGateway {
		t.Errorf("Me() error = %v, want an *APIError with status 502", err)
	}
}

func TestMeTokenError(t *testing.T) {
	errNoToken := errors.New("not signed in")
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("sent a request without a token")
	})
	c.Tokens = fakeTokens{err: errNoToken}

	_, err := c.Me(context.Background())

	// The original error must survive wrapping, so the CLI can recognize it.
	if !errors.Is(err, errNoToken) {
		t.Errorf("Me() error = %v, want it to wrap %v", err, errNoToken)
	}
}
