package graph

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// DriveItem is a file or folder in OneDrive.
type DriveItem struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Size         int64     `json:"size"` // bytes; for folders, the total of their contents
	LastModified time.Time `json:"lastModifiedDateTime"`

	// Exactly one of these is set. Pointers distinguish "absent" from
	// "present but empty".
	Folder *Folder `json:"folder"`
	File   *File   `json:"file"`
}

// Folder holds folder-specific details of a DriveItem.
type Folder struct {
	ChildCount int `json:"childCount"`
}

// File holds file-specific details of a DriveItem.
type File struct {
	MimeType string `json:"mimeType"`
}

// IsFolder reports whether the item is a folder.
func (i DriveItem) IsFolder() bool {
	return i.Folder != nil
}

// driveItemPage is one page of a collection of drive items.
type driveItemPage struct {
	Value    []DriveItem `json:"value"`
	NextLink string      `json:"@odata.nextLink"` // empty on the last page
}

// ListChildren returns the items in the OneDrive folder at path, which is
// relative to the root ("" or "/" for the root itself). It follows Graph's
// paging until every item has been fetched.
func (c *Client) ListChildren(ctx context.Context, path string) ([]DriveItem, error) {
	var items []DriveItem
	next := c.BaseURL + childrenPath(path)

	for next != "" {
		var page driveItemPage
		if err := c.getURL(ctx, next, &page); err != nil {
			return nil, fmt.Errorf("listing %q: %w", path, err)
		}
		items = append(items, page.Value...)
		next = page.NextLink
	}
	return items, nil
}

// childrenPath returns the Graph API path that lists the folder at path.
// Graph addresses items by path as /me/drive/root:/a/b:, and each segment
// must be escaped so that spaces, '#' or '?' in names are not misread.
func childrenPath(path string) string {
	path = strings.Trim(path, "/")
	if path == "" {
		return "/me/drive/root/children"
	}

	segments := strings.Split(path, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return "/me/drive/root:/" + strings.Join(segments, "/") + ":/children"
}
