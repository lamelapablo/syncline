package auth

import (
	"context"
	"sync"
	"time"
)

// expiryMargin is how long before its expiry a token is already treated as
// expired, so it does not run out in the middle of a request.
const expiryMargin = 2 * time.Minute

// TokenSource hands out valid access tokens, refreshing and saving them as
// needed. It is safe for concurrent use.
type TokenSource struct {
	client *Client
	store  *FileStore

	mu  sync.Mutex // guards tok, and makes concurrent callers share one refresh
	tok *Token     // nil until loaded from the store
}

// NewTokenSource returns a TokenSource that loads the token from store and
// refreshes it with client.
func NewTokenSource(client *Client, store *FileStore) *TokenSource {
	return &TokenSource{client: client, store: store}
}

// AccessToken returns an access token that is valid for at least
// expiryMargin. It returns ErrNoToken if the user never signed in, and
// ErrSignInRequired if the token can no longer be refreshed.
func (s *TokenSource) AccessToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.tok == nil {
		tok, err := s.store.Load()
		if err != nil {
			return "", err
		}
		s.tok = &tok
	}

	if s.client.clock().Add(expiryMargin).Before(s.tok.ExpiresAt) {
		return s.tok.AccessToken, nil
	}

	tok, err := s.client.RefreshToken(ctx, s.tok.RefreshToken)
	if err != nil {
		return "", err
	}
	// Save before using it: Microsoft may have rotated the refresh token, and
	// losing the new one would force the user to sign in again.
	if err := s.store.Save(tok); err != nil {
		return "", err
	}
	s.tok = &tok
	return tok.AccessToken, nil
}
