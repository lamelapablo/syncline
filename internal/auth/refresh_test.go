package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// refreshServer answers a refresh token request. It checks the form and
// replies with resp and the given status code.
func refreshServer(t *testing.T, status int, resp map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			t.Errorf("path = %s, want /token", r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parsing form: %v", err)
		}
		wantForm := map[string]string{
			"grant_type":    "refresh_token",
			"client_id":     "test-client-id",
			"refresh_token": "old-refresh-token",
			"scope":         Scope,
		}
		for key, want := range wantForm {
			if got := r.PostForm.Get(key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
		writeJSON(t, w, status, resp)
	}
}

func TestRefreshToken(t *testing.T) {
	c := newTestClient(t, refreshServer(t, http.StatusOK, map[string]any{
		"access_token":  "new-access-token",
		"refresh_token": "new-refresh-token",
		"expires_in":    3600,
	}))

	got, err := c.RefreshToken(context.Background(), "old-refresh-token")
	if err != nil {
		t.Fatalf("RefreshToken() error = %v", err)
	}

	want := Token{
		AccessToken:  "new-access-token",
		RefreshToken: "new-refresh-token",
		ExpiresAt:    testNow.Add(time.Hour),
	}
	if got != want {
		t.Errorf("RefreshToken() = %+v\nwant %+v", got, want)
	}
}

func TestRefreshTokenKeepsRefreshTokenWhenNoneReturned(t *testing.T) {
	c := newTestClient(t, refreshServer(t, http.StatusOK, map[string]any{
		"access_token": "new-access-token",
		"expires_in":   3600,
	}))

	got, err := c.RefreshToken(context.Background(), "old-refresh-token")
	if err != nil {
		t.Fatalf("RefreshToken() error = %v", err)
	}
	if got.RefreshToken != "old-refresh-token" {
		t.Errorf("RefreshToken = %q, want the old one kept", got.RefreshToken)
	}
}

func TestRefreshTokenRevoked(t *testing.T) {
	c := newTestClient(t, refreshServer(t, http.StatusBadRequest, map[string]any{
		"error":             "invalid_grant",
		"error_description": "AADSTS70008: The refresh token has expired.",
	}))

	_, err := c.RefreshToken(context.Background(), "old-refresh-token")

	if !errors.Is(err, ErrSignInRequired) {
		t.Errorf("error = %v, want %v", err, ErrSignInRequired)
	}
	var oauthErr *OAuthError
	if !errors.As(err, &oauthErr) {
		t.Errorf("error = %v, want it to keep the *OAuthError for details", err)
	}
}

func TestRefreshTokenOtherError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	})

	_, err := c.RefreshToken(context.Background(), "old-refresh-token")

	if err == nil || errors.Is(err, ErrSignInRequired) {
		t.Fatalf("error = %v, want a non-sign-in error", err)
	}
	if !strings.Contains(err.Error(), "refreshing token") {
		t.Errorf("error = %q, want it to say what failed", err)
	}
}
