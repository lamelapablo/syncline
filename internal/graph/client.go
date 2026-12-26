// Package graph is a small client for the Microsoft Graph REST API, limited
// to what Syncline needs: the signed-in user and their OneDrive.
package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultBaseURL is the Microsoft Graph v1.0 endpoint.
const DefaultBaseURL = "https://graph.microsoft.com/v1.0"

// TokenSource provides access tokens for Graph requests.
// *auth.TokenSource implements it.
type TokenSource interface {
	AccessToken(ctx context.Context) (string, error)
}

// Client sends authenticated requests to Microsoft Graph.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client // http.DefaultClient if nil
	Tokens     TokenSource

	// RetryDelay is the first wait before sending part of a file again; it
	// doubles each time. One second if zero.
	RetryDelay time.Duration
}

// NewClient returns a Client for the real Graph API that authenticates with
// tokens.
func NewClient(tokens TokenSource) *Client {
	return &Client{
		BaseURL:    DefaultBaseURL,
		HTTPClient: http.DefaultClient,
		Tokens:     tokens,
	}
}

// APIError is an error response from Microsoft Graph.
type APIError struct {
	StatusCode int    // HTTP status, e.g. 401
	Code       string // Graph error code, e.g. "itemNotFound"; may be empty
	Message    string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("graph: HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("graph: %s: %s", e.Code, e.Message)
}

// errorResponse is the JSON wire format of a Graph error.
type errorResponse struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// get sends an authenticated GET request for path (relative to BaseURL) and
// decodes the JSON response into out.
func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.getURL(ctx, c.BaseURL+path, out)
}

// getURL is like get but takes an absolute URL, such as a next-page link
// returned by Graph. The URL must be under BaseURL: the request carries the
// access token, which must never be sent to another host.
func (c *Client) getURL(ctx context.Context, rawURL string, out any) error {
	if !strings.HasPrefix(rawURL, c.BaseURL+"/") {
		return fmt.Errorf("refusing to send credentials to %q: not under %s", rawURL, c.BaseURL)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	return c.do(req, out)
}

// do authenticates and sends req, whose URL must be under BaseURL, and
// decodes the JSON response into out, or ignores it if out is nil. Any status
// other than 2xx is returned as an *APIError.
func (c *Client) do(req *http.Request, out any) error {
	token, err := c.Tokens.AccessToken(req.Context())
	if err != nil {
		return fmt.Errorf("getting access token: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return readAPIError(resp)
	}
	if out == nil {
		return nil // nothing to decode, such as 204 No Content
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

// readAPIError builds an *APIError from a failed response, using Graph's
// error details when the body contains them.
func readAPIError(resp *http.Response) error {
	apiErr := &APIError{StatusCode: resp.StatusCode}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err == nil {
		var er errorResponse
		if json.Unmarshal(body, &er) == nil {
			apiErr.Code = er.Error.Code
			apiErr.Message = er.Error.Message
		}
	}
	return apiErr
}
