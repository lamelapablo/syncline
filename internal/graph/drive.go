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
	CTag         string    `json:"cTag"` // changes whenever the content changes

	// ParentReference identifies the containing folder. Delta responses
	// leave out its Path, so paths must be rebuilt from parent IDs.
	ParentReference *ItemReference `json:"parentReference"`

	// At most one of these is set. Pointers distinguish "absent" from
	// "present but empty".
	Folder  *Folder   `json:"folder"`
	File    *File     `json:"file"`
	Root    *struct{} `json:"root"`    // set only on the drive's root folder
	Deleted *Deleted  `json:"deleted"` // set when a delta reports a deletion
}

// ItemReference points to another drive item.
type ItemReference struct {
	ID string `json:"id"`
}

// Deleted marks a drive item that was deleted.
type Deleted struct {
	State string `json:"state"`
}

// Folder holds folder-specific details of a DriveItem.
type Folder struct {
	ChildCount int `json:"childCount"`
}

// File holds file-specific details of a DriveItem.
type File struct {
	MimeType string `json:"mimeType"`
	Hashes   Hashes `json:"hashes"`
}

// Hashes are content hashes computed by OneDrive. Which ones are present
// depends on the account type; quickXorHash is available on all of them.
type Hashes struct {
	QuickXorHash string `json:"quickXorHash"`
	SHA1Hash     string `json:"sha1Hash"`
	SHA256Hash   string `json:"sha256Hash"`
}

// QuickXorHash returns the hash of the file's content, or "" if OneDrive did not
// give it. QuickXor computes the same one.
func (i DriveItem) QuickXorHash() string {
	if i.File == nil {
		return ""
	}
	return i.File.Hashes.QuickXorHash
}

// IsFolder reports whether the item is a folder.
func (i DriveItem) IsFolder() bool {
	return i.Folder != nil
}

// IsRoot reports whether the item is the root folder of the drive.
func (i DriveItem) IsRoot() bool {
	return i.Root != nil
}

// IsDeleted reports whether a delta response marks the item as deleted.
func (i DriveItem) IsDeleted() bool {
	return i.Deleted != nil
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
