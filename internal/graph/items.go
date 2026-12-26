package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Item returns the current metadata of the item with the given ID. If it does
// not exist, the error wraps an *APIError with status 404.
func (c *Client) Item(ctx context.Context, id string) (DriveItem, error) {
	var item DriveItem
	if err := c.get(ctx, itemPath(id), &item); err != nil {
		return DriveItem{}, fmt.Errorf("reading item %s: %w", id, err)
	}
	return item, nil
}

// CreateFolder creates an empty folder called name in the folder with ID
// parentID, and returns it. If the name is taken, the error wraps an
// *APIError with status 409.
func (c *Client) CreateFolder(ctx context.Context, parentID, name string) (DriveItem, error) {
	in := struct {
		Name             string   `json:"name"`
		Folder           struct{} `json:"folder"` // {} marks the new item as a folder
		ConflictBehavior string   `json:"@microsoft.graph.conflictBehavior"`
	}{Name: name, ConflictBehavior: "fail"}

	var item DriveItem
	if err := c.sendJSON(ctx, http.MethodPost, itemPath(parentID)+"/children", in, &item); err != nil {
		return DriveItem{}, fmt.Errorf("creating folder %q: %w", name, err)
	}
	return item, nil
}

// Move renames the item with the given ID to name and puts it in the folder
// with ID parentID, in one step. Pass the current parent to only rename, or
// the current name to only move.
func (c *Client) Move(ctx context.Context, id, parentID, name string) (DriveItem, error) {
	in := struct {
		Name            string        `json:"name"`
		ParentReference ItemReference `json:"parentReference"`
	}{Name: name, ParentReference: ItemReference{ID: parentID}}

	var item DriveItem
	if err := c.sendJSON(ctx, http.MethodPatch, itemPath(id), in, &item); err != nil {
		return DriveItem{}, fmt.Errorf("moving %s to %q: %w", id, name, err)
	}
	return item, nil
}

// SetModTime changes the item's modification date, which an upload sets to the
// moment it arrived. OneDrive drops the fractions of a second.
//
// It does so only if cTag is still the item's version; otherwise the error
// wraps an *APIError with status 412. So the version returned has the same
// content, even if its cTag is another one.
func (c *Client) SetModTime(ctx context.Context, id, cTag string, date time.Time) (DriveItem, error) {
	var in struct {
		FileSystemInfo struct {
			LastModified time.Time `json:"lastModifiedDateTime"`
		} `json:"fileSystemInfo"`
	}
	in.FileSystemInfo.LastModified = date.UTC()

	var item DriveItem
	header := http.Header{"If-Match": {cTag}}
	if err := c.sendJSONWith(ctx, header, http.MethodPatch, itemPath(id), in, &item); err != nil {
		return DriveItem{}, fmt.Errorf("setting the date of %s: %w", id, err)
	}
	return item, nil
}

// SameDate reports whether two dates of the same version of a file are the
// same one, before and after OneDrive dropped its fractions of a second.
func SameDate(a, b time.Time) bool { return a.Sub(b).Abs() < time.Second }

// Delete moves the item with the given ID, and everything inside it if it is
// a folder, to OneDrive's recycle bin.
//
// If cTag is not empty, the item is deleted only if that is still its current
// version; otherwise the error wraps an *APIError with status 412. Pass ""
// for folders: Graph does not always return a cTag for them.
func (c *Client) Delete(ctx context.Context, id, cTag string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.BaseURL+itemPath(id), nil)
	if err != nil {
		return fmt.Errorf("deleting %s: %w", id, err)
	}
	if cTag != "" {
		req.Header.Set("If-Match", cTag)
	}
	if err := c.do(req, nil); err != nil {
		return fmt.Errorf("deleting %s: %w", id, err)
	}
	return nil
}

// itemPath returns the Graph API path of the item with the given ID.
func itemPath(id string) string {
	return "/me/drive/items/" + url.PathEscape(id)
}

// sendJSON sends in as JSON to path (relative to BaseURL) and decodes the
// response into out.
func (c *Client) sendJSON(ctx context.Context, method, path string, in, out any) error {
	return c.sendJSONWith(ctx, http.Header{}, method, path, in, out)
}

// sendJSONWith is sendJSON with extra headers.
func (c *Client) sendJSONWith(ctx context.Context, header http.Header, method, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encoding request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, out)
}
