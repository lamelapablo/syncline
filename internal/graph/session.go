package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MaxFileSize is the largest file, in bytes, that OneDrive stores.
const MaxFileSize = 250_000_000_000

// fragmentSize is how much of a file goes in one request of an upload session.
// Graph requires a multiple of 320 KiB, and recommends 10 MiB.
const fragmentSize = 10 << 20

// fragmentTimeout limits one such request. Without it, a connection that died
// silently would block the upload forever.
const fragmentTimeout = 10 * time.Minute

// fragmentAttempts is how often a fragment is tried before giving up. The
// session stays valid, so the caller can continue later.
const fragmentAttempts = 3

// ErrSessionExpired means an upload session no longer exists. The upload has
// to start over in a new one.
var ErrSessionExpired = errors.New("upload session expired")

// StartCreate starts an upload session for a new file called name in the
// folder with ID parentID, and returns its URL. If the name is taken, this
// call or the end of the upload fails with an *APIError with status 409.
//
// The URL works without an access token: treat it as a secret.
func (c *Client) StartCreate(ctx context.Context, parentID, name string) (string, error) {
	uploadURL, err := c.startSession(ctx, itemPath(parentID)+":/"+url.PathEscape(name)+":", "fail")
	if err != nil {
		return "", fmt.Errorf("starting the upload of %q: %w", name, err)
	}
	return uploadURL, nil
}

// StartReplace is like StartCreate, for new content of the file with the
// given ID.
func (c *Client) StartReplace(ctx context.Context, id string) (string, error) {
	uploadURL, err := c.startSession(ctx, itemPath(id), "replace")
	if err != nil {
		return "", fmt.Errorf("starting the upload of %s: %w", id, err)
	}
	return uploadURL, nil
}

func (c *Client) startSession(ctx context.Context, path, conflictBehavior string) (string, error) {
	in := map[string]any{"item": map[string]any{"@microsoft.graph.conflictBehavior": conflictBehavior}}
	var out struct {
		UploadURL string `json:"uploadUrl"`
	}
	if err := c.sendJSON(ctx, http.MethodPost, path+"/createUploadSession", in, &out); err != nil {
		return "", err
	}
	if out.UploadURL == "" {
		return "", errors.New("the answer has no upload URL")
	}
	return out.UploadURL, nil
}

// SendSession sends the size bytes of r through the session at uploadURL and
// returns the resulting item. If an earlier call failed, it continues after
// the last fragment that arrived.
//
// before is called ahead of each fragment: sent is how many bytes have arrived
// so far, and last says whether that fragment completes the file. If it returns an error, SendSession stops and returns
// it, and the file on OneDrive has not changed.
func (c *Client) SendSession(ctx context.Context, uploadURL string, r io.ReaderAt, size int64, before func(sent int64, last bool) error) (DriveItem, error) {
	offset, err := c.sessionOffset(ctx, uploadURL, size)
	if err != nil {
		return DriveItem{}, err
	}
	for failures := 0; ; {
		n := min(fragmentSize, size-offset)
		if err := before(offset, offset+n == size); err != nil {
			return DriveItem{}, err
		}
		item, next, err := c.sendFragment(ctx, uploadURL, io.NewSectionReader(r, offset, n), offset, size)
		if err == nil && item != nil {
			return *item, nil
		}
		if err == nil {
			if next <= offset || next >= size {
				return DriveItem{}, fmt.Errorf("the server expects byte %d after a fragment that starts at %d", next, offset)
			}
			offset, failures = next, 0
			continue
		}

		failures++
		if failures == fragmentAttempts || !temporary(err) {
			return DriveItem{}, err
		}
		if err := sleep(ctx, c.retryDelay()<<(failures-1)); err != nil {
			return DriveItem{}, err
		}
		// Ask what arrived: the fragment may have, even if its answer did not.
		if offset, err = c.sessionOffset(ctx, uploadURL, size); err != nil {
			return DriveItem{}, err
		}
	}
}

// CancelSession discards the session at uploadURL and what was sent to it.
func (c *Client) CancelSession(ctx context.Context, uploadURL string) error {
	resp, err := c.sessionRequest(ctx, http.MethodDelete, uploadURL, nil, 0, "")
	if err != nil {
		return fmt.Errorf("canceling an upload: %w", err)
	}
	return resp.Body.Close()
}

// sessionStatus is what the upload host answers until the file is complete.
type sessionStatus struct {
	NextExpectedRanges []string `json:"nextExpectedRanges"` // such as "26-" or "26-99"
}

// next returns the first byte the server is missing.
func (s sessionStatus) next() (int64, error) {
	if len(s.NextExpectedRanges) == 0 {
		return 0, errors.New("the upload session does not say what is missing")
	}
	start, _, _ := strings.Cut(s.NextExpectedRanges[0], "-")
	n, err := strconv.ParseInt(start, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("reading the state of the upload: %w", err)
	}
	return n, nil
}

// sessionOffset asks the server from which byte to continue.
func (c *Client) sessionOffset(ctx context.Context, uploadURL string, size int64) (int64, error) {
	resp, err := c.sessionRequest(ctx, http.MethodGet, uploadURL, nil, 0, "")
	if err != nil {
		return 0, fmt.Errorf("resuming an upload: %w", err)
	}
	defer resp.Body.Close()
	var status sessionStatus
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return 0, fmt.Errorf("resuming an upload: %w", err)
	}
	offset, err := status.next()
	if err != nil {
		return 0, err
	}
	if offset < 0 || offset >= size {
		return 0, fmt.Errorf("the server expects byte %d of a file of %d", offset, size)
	}
	return offset, nil
}

// sendFragment sends one fragment that starts at offset. It returns the item
// if that completed the file, or else the byte the server expects next.
func (c *Client) sendFragment(ctx context.Context, uploadURL string, fragment *io.SectionReader, offset, size int64) (*DriveItem, int64, error) {
	contentRange := fmt.Sprintf("bytes %d-%d/%d", offset, offset+fragment.Size()-1, size)
	resp, err := c.sessionRequest(ctx, http.MethodPut, uploadURL, fragment, fragment.Size(), contentRange)
	if err != nil {
		return nil, 0, fmt.Errorf("sending %s: %w", contentRange, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusAccepted {
		var status sessionStatus
		if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
			return nil, 0, fmt.Errorf("decoding response: %w", err)
		}
		next, err := status.next()
		return nil, next, err
	}
	var item DriveItem
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return nil, 0, fmt.Errorf("decoding response: %w", err)
	}
	return &item, 0, nil
}

// sessionRequest sends a request to an upload URL, which is on another host
// and must not get the access token. Any status other than 2xx is an error.
func (c *Client) sessionRequest(ctx context.Context, method, uploadURL string, body io.Reader, size int64, contentRange string) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, fragmentTimeout)
	req, err := http.NewRequestWithContext(ctx, method, uploadURL, body)
	if err != nil {
		cancel()
		return nil, withoutURL(err)
	}
	if body != nil {
		req.ContentLength = size
		req.Header.Set("Content-Range", contentRange)
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		cancel()
		return nil, withoutURL(err)
	}
	resp.Body = cancelOnClose{resp.Body, cancel}
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return resp, nil
	}
	defer resp.Body.Close()
	err = readAPIError(resp)
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		err = fmt.Errorf("%w: %w", ErrSessionExpired, err)
	}
	return nil, err
}

// cancelOnClose releases a request's context once its answer has been read.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	defer c.cancel()
	return c.ReadCloser.Close()
}

// withoutURL removes the URL that net/http puts in its errors: anyone who
// reads an upload URL in a log could use it.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// temporary reports whether sending the same fragment again may work: the
// connection failed, or the server is busy or already has that fragment.
func temporary(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return true
	}
	return apiErr.StatusCode >= 500 && apiErr.StatusCode != http.StatusInsufficientStorage ||
		apiErr.StatusCode == http.StatusTooManyRequests ||
		apiErr.StatusCode == http.StatusRequestedRangeNotSatisfiable
}

func (c *Client) retryDelay() time.Duration {
	if c.RetryDelay > 0 {
		return c.RetryDelay
	}
	return time.Second
}

// sleep waits for d, or until ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
