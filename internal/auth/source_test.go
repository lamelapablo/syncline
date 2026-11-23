package auth

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newTestSource returns a TokenSource backed by a store in a temporary
// directory that already holds saved (unless saved is nil), and a refresh
// server running handler. calls counts the requests the server received.
func newTestSource(t *testing.T, saved *Token, handler http.HandlerFunc) (src *TokenSource, store *FileStore, calls *atomic.Int32) {
	t.Helper()
	calls = &atomic.Int32{}
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler(w, r)
	})
	store = NewFileStore(filepath.Join(t.TempDir(), "token.json"))
	if saved != nil {
		if err := store.Save(*saved); err != nil {
			t.Fatalf("saving initial token: %v", err)
		}
	}
	return NewTokenSource(c, store), store, calls
}

func savedToken(expiresIn time.Duration) *Token {
	return &Token{
		AccessToken:  "old-access-token",
		RefreshToken: "old-refresh-token",
		ExpiresAt:    testNow.Add(expiresIn),
	}
}

var refreshedResponse = map[string]any{
	"access_token":  "new-access-token",
	"refresh_token": "new-refresh-token",
	"expires_in":    3600,
}

func TestTokenSourceReturnsValidToken(t *testing.T) {
	src, _, calls := newTestSource(t, savedToken(time.Hour), func(w http.ResponseWriter, r *http.Request) {
		t.Error("refreshed a token that was still valid")
	})

	got, err := src.AccessToken(context.Background())
	if err != nil {
		t.Fatalf("AccessToken() error = %v", err)
	}
	if got != "old-access-token" {
		t.Errorf("AccessToken() = %q, want %q", got, "old-access-token")
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("server calls = %d, want 0", n)
	}
}

func TestTokenSourceRefreshes(t *testing.T) {
	tests := []struct {
		name      string
		expiresIn time.Duration
	}{
		{"already expired", -time.Minute},
		{"about to expire", 30 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, store, _ := newTestSource(t, savedToken(tt.expiresIn),
				refreshServer(t, http.StatusOK, refreshedResponse))

			got, err := src.AccessToken(context.Background())
			if err != nil {
				t.Fatalf("AccessToken() error = %v", err)
			}
			if got != "new-access-token" {
				t.Errorf("AccessToken() = %q, want %q", got, "new-access-token")
			}

			stored, err := store.Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if stored.RefreshToken != "new-refresh-token" {
				t.Errorf("stored RefreshToken = %q, want the new one saved", stored.RefreshToken)
			}
		})
	}
}

func TestTokenSourceRefreshesOnlyOnce(t *testing.T) {
	src, _, calls := newTestSource(t, savedToken(-time.Minute),
		refreshServer(t, http.StatusOK, refreshedResponse))

	// Many goroutines asking at once, as the sync engine will do.
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := src.AccessToken(context.Background()); err != nil {
				t.Errorf("AccessToken() error = %v", err)
			}
		}()
	}
	wg.Wait()

	if n := calls.Load(); n != 1 {
		t.Errorf("server calls = %d, want 1", n)
	}
}

func TestTokenSourceNotSignedIn(t *testing.T) {
	src, _, _ := newTestSource(t, nil, func(w http.ResponseWriter, r *http.Request) {
		t.Error("contacted the server without a saved token")
	})

	_, err := src.AccessToken(context.Background())
	if !errors.Is(err, ErrNoToken) {
		t.Errorf("AccessToken() error = %v, want %v", err, ErrNoToken)
	}
}

func TestTokenSourceRefreshRejected(t *testing.T) {
	src, store, _ := newTestSource(t, savedToken(-time.Minute),
		refreshServer(t, http.StatusBadRequest, map[string]any{"error": "invalid_grant"}))

	_, err := src.AccessToken(context.Background())
	if !errors.Is(err, ErrSignInRequired) {
		t.Errorf("AccessToken() error = %v, want %v", err, ErrSignInRequired)
	}

	stored, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if stored.RefreshToken != "old-refresh-token" {
		t.Errorf("stored token changed to %+v after a failed refresh", stored)
	}
}
