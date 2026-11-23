package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"
)

// Errors that end the device code flow because of something the user did,
// or did not do, in the browser.
var (
	ErrAuthorizationDeclined = errors.New("sign-in was declined")
	ErrDeviceCodeExpired     = errors.New("sign-in code expired before it was used")
)

// slowDownStep is how much the polling interval grows each time the server
// answers slow_down (RFC 8628, section 3.5).
const slowDownStep = 5 * time.Second

// Token holds the credentials obtained after the user signs in.
type Token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// tokenResponse is the JSON wire format of a successful token response.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"` // seconds
}

// PollToken waits for the user to finish signing in with dc and returns the
// resulting token. It polls the token endpoint every dc.Interval until the
// user approves or declines, the code expires, or ctx is canceled.
func (c *Client) PollToken(ctx context.Context, dc DeviceCode) (Token, error) {
	interval := dc.Interval
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"client_id":   {c.ClientID},
		"device_code": {dc.DeviceCode},
	}

	for {
		if !c.clock().Before(dc.ExpiresAt) {
			return Token{}, ErrDeviceCodeExpired
		}
		if err := c.wait(ctx, interval); err != nil {
			return Token{}, err
		}

		tok, err := c.requestToken(ctx, form)
		if err == nil {
			return tok, nil
		}

		var oauthErr *OAuthError
		if !errors.As(err, &oauthErr) {
			return Token{}, fmt.Errorf("polling for token: %w", err)
		}
		switch oauthErr.Code {
		case "authorization_pending":
			// The user has not finished yet; keep polling.
		case "slow_down":
			interval += slowDownStep
		case "authorization_declined":
			return Token{}, ErrAuthorizationDeclined
		case "expired_token":
			return Token{}, ErrDeviceCodeExpired
		default:
			return Token{}, fmt.Errorf("polling for token: %w", err)
		}
	}
}

// requestToken calls the token endpoint with form and converts the response
// into a Token.
func (c *Client) requestToken(ctx context.Context, form url.Values) (Token, error) {
	var resp tokenResponse
	if err := c.postForm(ctx, "token", form, &resp); err != nil {
		return Token{}, err
	}
	return Token{
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		ExpiresAt:    c.clock().Add(time.Duration(resp.ExpiresIn) * time.Second),
	}, nil
}
