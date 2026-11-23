package graph

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// Download writes the content of the file with the given ID to w and returns
// the number of bytes written.
//
// Graph answers with a redirect to a short-lived, pre-authenticated URL on a
// different host. Download follows it itself, without the access token: the
// URL needs none, and the token must never be sent outside Graph.
func (c *Client) Download(ctx context.Context, id string, w io.Writer) (int64, error) {
	n, err := c.download(ctx, id, w)
	if err != nil {
		return n, fmt.Errorf("downloading %s: %w", id, err)
	}
	return n, nil
}

func (c *Client) download(ctx context.Context, id string, w io.Writer) (int64, error) {
	token, err := c.Tokens.AccessToken(ctx)
	if err != nil {
		return 0, fmt.Errorf("getting access token: %w", err)
	}

	contentURL := c.BaseURL + "/me/drive/items/" + url.PathEscape(id) + "/content"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, contentURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	// A copy of the HTTP client that hands redirects back to us instead of
	// following them, so we decide what the next request carries.
	noRedirect := *c.httpClient()
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	resp, err := noRedirect.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
		return io.Copy(w, resp.Body)
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		location, err := resp.Location()
		if err != nil {
			return 0, fmt.Errorf("redirect without a valid location: %w", err)
		}
		return c.fetchUnauthenticated(ctx, location.String(), w)
	default:
		return 0, readAPIError(resp)
	}
}

// fetchUnauthenticated downloads rawURL, a pre-authenticated download URL,
// with no Authorization header.
func (c *Client) fetchUnauthenticated(ctx context.Context, rawURL string, w io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, errors.New("download host returned " + resp.Status)
	}
	return io.Copy(w, resp.Body)
}
