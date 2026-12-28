package graph

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// Download writes the content of the file with the given ID to w and returns
// the number of bytes written. If the content does not have the hash that
// OneDrive gives of it, the error wraps a *DamagedError.
//
// The content comes from a short-lived, pre-authenticated URL on a different
// host. The request for it does not carry the access token: the URL needs none,
// and the token must never be sent outside Graph.
func (c *Client) Download(ctx context.Context, id string, w io.Writer) (int64, error) {
	n, err := c.download(ctx, id, w)
	if err != nil {
		return n, fmt.Errorf("downloading %s: %w", id, err)
	}
	return n, nil
}

func (c *Client) download(ctx context.Context, id string, w io.Writer) (int64, error) {
	// Read now, so that the hash and the URL are of the same version.
	var item struct {
		DriveItem        // embedded: its fields are decoded as if they were here
		URL       string `json:"@microsoft.graph.downloadUrl"`
	}
	if err := c.get(ctx, itemPath(id), &item); err != nil {
		return 0, err
	}

	var hash QuickXor
	w = io.MultiWriter(w, &hash)
	var n int64
	var err error
	if item.URL != "" {
		n, err = c.fetchUnauthenticated(ctx, item.URL, w)
	} else {
		n, err = c.downloadContent(ctx, id, w)
	}
	if err != nil {
		return n, err
	}
	if want := item.QuickXorHash(); want != "" && want != hash.Sum() {
		return n, &DamagedError{Got: hash.Sum(), Want: want}
	}
	return n, nil
}

// downloadContent downloads a file for which OneDrive gave no URL. Graph answers
// with a redirect to one, which downloadContent follows itself, without the
// access token.
func (c *Client) downloadContent(ctx context.Context, id string, w io.Writer) (int64, error) {
	token, err := c.Tokens.AccessToken(ctx)
	if err != nil {
		return 0, fmt.Errorf("getting access token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+itemPath(id)+"/content", nil)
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
		return 0, withoutURL(err)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, withoutURL(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, errors.New("download host returned " + resp.Status)
	}
	return io.Copy(w, resp.Body)
}

// DamagedError means that a file arrived, but not as OneDrive describes it.
type DamagedError struct {
	Got, Want string // quickXorHashes
}

func (e *DamagedError) Error() string {
	return fmt.Sprintf("damaged content: its hash is %s, not %s", e.Got, e.Want)
}
