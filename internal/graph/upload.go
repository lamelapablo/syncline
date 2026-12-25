package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// MaxSimpleUpload is the largest file, in bytes, that Graph accepts in a
// single request. Larger files need an upload session.
const MaxSimpleUpload = 250_000_000

// ErrTooLarge means a file is over MaxSimpleUpload.
var ErrTooLarge = errors.New("file too large for a simple upload")

// CreateFile uploads size bytes from r as a new file called name in the
// folder with ID parentID, and returns the created item. It never overwrites:
// if the name is taken, the error wraps an *APIError with status 409.
func (c *Client) CreateFile(ctx context.Context, parentID, name string, r io.Reader, size int64) (DriveItem, error) {
	path := "/me/drive/items/" + url.PathEscape(parentID) + ":/" + url.PathEscape(name) + ":/content"
	// Without this, Graph would silently replace a file with the same name.
	query := url.Values{"@microsoft.graph.conflictBehavior": {"fail"}}

	item, err := c.upload(ctx, path+"?"+query.Encode(), r, size)
	if err != nil {
		return DriveItem{}, fmt.Errorf("creating %q: %w", name, err)
	}
	return item, nil
}

// ReplaceFile replaces the content of the file with the given ID with size
// bytes from r, and returns the updated item. It does not check whether the
// file changed on OneDrive in the meantime; the caller must do that first.
func (c *Client) ReplaceFile(ctx context.Context, id string, r io.Reader, size int64) (DriveItem, error) {
	item, err := c.upload(ctx, "/me/drive/items/"+url.PathEscape(id)+"/content", r, size)
	if err != nil {
		return DriveItem{}, fmt.Errorf("replacing %s: %w", id, err)
	}
	return item, nil
}

// upload sends size bytes from r in a PUT request to path (relative to
// BaseURL). It does not close r.
func (c *Client) upload(ctx context.Context, path string, r io.Reader, size int64) (DriveItem, error) {
	if size > MaxSimpleUpload {
		return DriveItem{}, fmt.Errorf("%w: %d bytes", ErrTooLarge, size)
	}

	token, err := c.Tokens.AccessToken(ctx)
	if err != nil {
		return DriveItem{}, fmt.Errorf("getting access token: %w", err)
	}

	// The HTTP client closes the body if it is an io.Closer, such as an
	// *os.File. NopCloser hides that: whoever opened r closes it.
	body := io.NopCloser(r)
	if size == 0 {
		// With any other body, a ContentLength of 0 means "unknown".
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.BaseURL+path, body)
	if err != nil {
		return DriveItem{}, err
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return DriveItem{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return DriveItem{}, readAPIError(resp)
	}
	var item DriveItem
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return DriveItem{}, fmt.Errorf("decoding response: %w", err)
	}
	return item, nil
}
