package graph

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// ErrResyncRequired means a saved delta link is no longer accepted. The
// caller must start over with an empty link and reconcile everything.
var ErrResyncRequired = errors.New("delta link expired; full resync required")

// DeltaResult is the outcome of a delta query.
type DeltaResult struct {
	// Items changed since the link that was passed in (or every item, for
	// an initial query), in the order Graph returned them: a parent always
	// comes before its children.
	Items []DriveItem

	// DeltaLink is the URL to pass to the next Delta call to get only the
	// changes made after this one.
	DeltaLink string
}

// deltaPage is one page of a delta response. Exactly one of the links is
// set: NextLink while there are more pages, DeltaLink on the last one.
type deltaPage struct {
	Value     []DriveItem `json:"value"`
	NextLink  string      `json:"@odata.nextLink"`
	DeltaLink string      `json:"@odata.deltaLink"`
}

// Delta returns the changes to the whole drive since link, a DeltaLink from
// an earlier call. An empty link starts from scratch and returns every item.
// If Graph no longer accepts link, the error wraps ErrResyncRequired.
func (c *Client) Delta(ctx context.Context, link string) (DeltaResult, error) {
	next := link
	if next == "" {
		next = c.BaseURL + "/me/drive/root/delta"
	}

	var result DeltaResult
	for next != "" {
		var page deltaPage
		if err := c.getURL(ctx, next, &page); err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusGone {
				return DeltaResult{}, fmt.Errorf("%w: %w", ErrResyncRequired, err)
			}
			return DeltaResult{}, fmt.Errorf("reading drive changes: %w", err)
		}
		result.Items = append(result.Items, page.Value...)
		next = page.NextLink
		result.DeltaLink = page.DeltaLink
	}

	if result.DeltaLink == "" {
		return DeltaResult{}, errors.New("reading drive changes: last page has no delta link")
	}
	return result, nil
}
