// Package auth signs users in to Microsoft with the OAuth 2.0 device
// authorization grant ("device code flow") and manages their tokens.
package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultClientID is the application (client) ID of the Syncline app
	// registration in Microsoft Entra. It identifies the app, not the user,
	// and is not a secret.
	DefaultClientID = "315f41cf-0840-4826-98b8-88f82d72ac09"

	// DefaultAuthority is the Microsoft identity platform v2.0 endpoint for
	// both work or school and personal Microsoft accounts.
	DefaultAuthority = "https://login.microsoftonline.com/common/oauth2/v2.0"

	// Scope lists the delegated permissions Syncline asks for.
	// offline_access is what makes the server return a refresh token.
	Scope = "Files.ReadWrite offline_access User.Read"
)

// Client talks to the Microsoft identity platform. The zero value is not
// usable; set at least ClientID and Authority, or use NewClient.
type Client struct {
	ClientID   string
	Authority  string       // base URL of the OAuth 2.0 endpoints
	HTTPClient *http.Client // http.DefaultClient if nil

	// Replaced in tests so they neither depend on the real clock nor wait.
	now   func() time.Time                                 // time.Now if nil
	sleep func(ctx context.Context, d time.Duration) error // sleepContext if nil
}

// NewClient returns a Client configured for the Syncline app registration.
func NewClient() *Client {
	return &Client{
		ClientID:   DefaultClientID,
		Authority:  DefaultAuthority,
		HTTPClient: http.DefaultClient,
	}
}

// OAuthError is an error response from the OAuth 2.0 server, as defined in
// RFC 6749 section 5.2.
type OAuthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *OAuthError) Error() string {
	if e.Description == "" {
		return e.Code
	}
	return e.Code + ": " + e.Description
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *Client) wait(ctx context.Context, d time.Duration) error {
	if c.sleep != nil {
		return c.sleep(ctx, d)
	}
	return sleepContext(ctx, d)
}

// sleepContext waits for d, returning early with the context's error if ctx
// is canceled first.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

// postForm sends form to the endpoint (relative to Authority) and decodes a
// successful JSON response into out. Error responses are returned as
// *OAuthError when the server sends one.
func (c *Client) postForm(ctx context.Context, endpoint string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.Authority+"/"+endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var oauthErr OAuthError
		if json.Unmarshal(body, &oauthErr) == nil && oauthErr.Code != "" {
			return &oauthErr
		}
		return fmt.Errorf("unexpected response: %s", resp.Status)
	}

	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}
