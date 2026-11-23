package graph

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestDeltaInitialFollowsPagesToDeltaLink(t *testing.T) {
	// Every page uses the same path; the token query parameter tells them apart.
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		if r.URL.Path != "/me/drive/root/delta" {
			t.Errorf("path = %s, want /me/drive/root/delta", r.URL.Path)
		}
		switch r.URL.Query().Get("token") {
		case "":
			writeJSON(t, w, http.StatusOK, map[string]any{
				"value":           []any{map[string]any{"id": "root", "root": map[string]any{}}},
				"@odata.nextLink": base + "/me/drive/root/delta?token=page2",
			})
		case "page2":
			writeJSON(t, w, http.StatusOK, map[string]any{
				"value":            []any{map[string]any{"id": "a", "name": "a.txt"}},
				"@odata.deltaLink": base + "/me/drive/root/delta?token=next-time",
			})
		default:
			t.Errorf("unexpected token %q", r.URL.Query().Get("token"))
		}
	})

	got, err := c.Delta(context.Background(), "")
	if err != nil {
		t.Fatalf("Delta() error = %v", err)
	}

	if len(got.Items) != 2 || got.Items[0].ID != "root" || got.Items[1].ID != "a" {
		t.Errorf("Items = %+v, want root and a", got.Items)
	}
	if !strings.HasSuffix(got.DeltaLink, "/me/drive/root/delta?token=next-time") {
		t.Errorf("DeltaLink = %q, want the link from the last page", got.DeltaLink)
	}
}

func TestDeltaResumesFromDeltaLink(t *testing.T) {
	var requested string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		requested = r.URL.RawQuery
		writeJSON(t, w, http.StatusOK, map[string]any{
			"value":            []any{},
			"@odata.deltaLink": "http://" + r.Host + "/me/drive/root/delta?token=newer",
		})
	})

	_, err := c.Delta(context.Background(), c.BaseURL+"/me/drive/root/delta?token=saved")
	if err != nil {
		t.Fatalf("Delta() error = %v", err)
	}
	if requested != "token=saved" {
		t.Errorf("query = %q, want the saved delta link to be used", requested)
	}
}

func TestDeltaDecodesSyncFields(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{
			"value": []any{
				map[string]any{
					"id":              "f1",
					"name":            "notes.txt",
					"cTag":            "content-tag-1",
					"parentReference": map[string]any{"id": "root-id"},
					"file": map[string]any{
						"mimeType": "text/plain",
						"hashes":   map[string]any{"quickXorHash": "abc=", "sha1Hash": "DEF"},
					},
				},
				map[string]any{
					"id":      "gone",
					"deleted": map[string]any{"state": "deleted"},
				},
			},
			"@odata.deltaLink": "http://" + r.Host + "/me/drive/root/delta?token=x",
		})
	})

	got, err := c.Delta(context.Background(), "")
	if err != nil {
		t.Fatalf("Delta() error = %v", err)
	}

	file, gone := got.Items[0], got.Items[1]
	if file.CTag != "content-tag-1" || file.ParentReference == nil || file.ParentReference.ID != "root-id" {
		t.Errorf("file = %+v, want cTag and parent ID decoded", file)
	}
	if file.File.Hashes.QuickXorHash != "abc=" || file.File.Hashes.SHA1Hash != "DEF" {
		t.Errorf("hashes = %+v, want quickXorHash and sha1Hash", file.File.Hashes)
	}
	if !gone.IsDeleted() || file.IsDeleted() {
		t.Errorf("IsDeleted: gone = %v, file = %v; want true, false", gone.IsDeleted(), file.IsDeleted())
	}
}

func TestDeltaResyncRequired(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusGone, map[string]any{
			"error": map[string]any{"code": "resyncRequired", "message": "Resync required."},
		})
	})

	_, err := c.Delta(context.Background(), c.BaseURL+"/me/drive/root/delta?token=old")
	if !errors.Is(err, ErrResyncRequired) {
		t.Errorf("Delta() error = %v, want %v", err, ErrResyncRequired)
	}
}

func TestDeltaWithoutDeltaLinkFails(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"value": []any{}})
	})

	if _, err := c.Delta(context.Background(), ""); err == nil {
		t.Error("Delta() error = nil, want an error when the last page has no delta link")
	}
}
