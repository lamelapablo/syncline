package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
)

// ErrSignInRequired means the refresh token no longer works (it expired, was
// revoked, or the password changed) and the user must run login again.
var ErrSignInRequired = errors.New("sign-in required")

// RefreshToken exchanges a refresh token for a new access token. If the
// server does not send a new refresh token, the old one is kept.
func (c *Client) RefreshToken(ctx context.Context, refreshToken string) (Token, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {c.ClientID},
		"refresh_token": {refreshToken},
		"scope":         {Scope},
	}

	tok, err := c.requestToken(ctx, form)
	if err != nil {
		var oauthErr *OAuthError
		if errors.As(err, &oauthErr) && oauthErr.Code == "invalid_grant" {
			// Wrap both: callers check ErrSignInRequired, and the OAuth
			// details stay available for diagnostics.
			return Token{}, fmt.Errorf("%w: %w", ErrSignInRequired, err)
		}
		return Token{}, fmt.Errorf("refreshing token: %w", err)
	}

	if tok.RefreshToken == "" {
		tok.RefreshToken = refreshToken
	}
	return tok, nil
}
