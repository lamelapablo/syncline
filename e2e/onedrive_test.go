package e2e

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
)

// The hosts that Syncline talks to. The last two have made-up names: OneDrive
// says where to download from and upload to.
const (
	graphHost    = "graph.microsoft.com"
	loginHost    = "login.microsoftonline.com"
	downloadHost = "download.test"
	uploadHost   = "upload.test"
)

const (
	accessToken  = "e2e-access-token"
	refreshToken = "e2e-refresh-token"
)

const graphURL = "https://" + graphHost + "/v1.0"

// oneDrive imitates the part of Microsoft's services that Syncline uses. It
// keeps the drive in memory.
type oneDrive struct {
	mu       sync.Mutex
	items    map[string]*item
	seq      int // counts changes; the last one an item had is its version
	sessions map[string]*session
	pages    map[string][]map[string]any // what is left of a delta answer
	polls    int                         // how often the sign-in was asked for

	downloads       map[string]int // by path
	damage          int            // how many downloads are to arrive damaged
	sessionsStarted int
	// onFragment, if set, is called with the number of each fragment, from 1.
	// If it returns false, the connection breaks after half of the fragment.
	onFragment func(n int) bool
	fragments  int

	problems []string // requests that Syncline should not make
}

type item struct {
	id, parent, name string
	folder, deleted  bool
	content          []byte
	modTime          time.Time
	seq              int
}

func (i *item) cTag() string { return "c" + strconv.Itoa(i.seq) }

// session is an upload in parts.
type session struct {
	replaces     string // ID of the file, or "" for a new one
	parent, name string
	received     []byte
}

// newOneDrive returns a drive with the given files, by path. Their folders are
// created too.
func newOneDrive(files map[string]string) *oneDrive {
	d := &oneDrive{
		items:     map[string]*item{"root": {id: "root", name: "root", folder: true}},
		sessions:  map[string]*session{},
		pages:     map[string][]map[string]any{},
		downloads: map[string]int{},
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		d.put(p, files[p])
	}
	return d
}

// put creates or changes a file, as another device would.
func (d *oneDrive) put(p, content string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	parent := "root"
	dir, name := path.Split(p)
	for _, folder := range strings.FieldsFunc(dir, func(r rune) bool { return r == '/' }) {
		it := d.child(parent, folder)
		if it == nil {
			it = d.add(parent, folder)
			it.folder = true
		}
		parent = it.id
	}
	it := d.child(parent, name)
	if it == nil {
		it = d.add(parent, name)
	}
	d.write(it, []byte(content))
}

// remove deletes a file or folder, as another device would.
func (d *oneDrive) remove(p string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.delete(d.find(p))
}

// rename gives a file or folder another name, as another device would.
func (d *oneDrive) rename(p, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	it := d.find(p)
	it.name = name
	d.touch(it)
}

// files returns every path and its content. Folders end in a slash.
func (d *oneDrive) files() map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	all := map[string]string{}
	for _, it := range d.items {
		switch {
		case it.deleted || it.id == "root":
		case it.folder:
			all[d.path(it)+"/"] = ""
		default:
			all[d.path(it)] = string(it.content)
		}
	}
	return all
}

// downloaded returns how often the file at p was downloaded.
func (d *oneDrive) downloaded(p string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.downloads[p]
}

// What follows expects d.mu to be held.

func (d *oneDrive) add(parent, name string) *item {
	it := &item{id: fmt.Sprintf("item-%d", len(d.items)), parent: parent, name: name, modTime: time.Now()}
	d.items[it.id] = it
	d.touch(it)
	return it
}

func (d *oneDrive) touch(it *item) {
	d.seq++
	it.seq = d.seq
}

func (d *oneDrive) write(it *item, content []byte) {
	it.content, it.modTime = content, time.Now()
	d.touch(it)
}

func (d *oneDrive) delete(it *item) {
	for _, child := range d.children(it.id) {
		d.delete(child)
	}
	it.deleted = true
	d.touch(it)
}

func (d *oneDrive) children(parent string) []*item {
	var all []*item
	for _, it := range d.items {
		if it.parent == parent && !it.deleted {
			all = append(all, it)
		}
	}
	slices.SortFunc(all, func(a, b *item) int { return cmp.Compare(a.name, b.name) })
	return all
}

// child returns the item called name in a folder, or nil. OneDrive ignores
// case.
func (d *oneDrive) child(parent, name string) *item {
	for _, it := range d.children(parent) {
		if strings.EqualFold(it.name, name) {
			return it
		}
	}
	return nil
}

// find returns the item at a path, or nil.
func (d *oneDrive) find(p string) *item {
	it := d.items["root"]
	for _, name := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' }) {
		if it = d.child(it.id, name); it == nil {
			return nil
		}
	}
	return it
}

func (d *oneDrive) path(it *item) string {
	if it.parent == "root" {
		return it.name
	}
	return d.path(d.items[it.parent]) + "/" + it.name
}

func (d *oneDrive) problem(format string, args ...any) {
	d.problems = append(d.problems, fmt.Sprintf(format, args...))
}

func (d *oneDrive) json(it *item) map[string]any {
	out := map[string]any{"id": it.id, "name": it.name}
	if it.parent != "" {
		out["parentReference"] = map[string]any{"id": it.parent}
	}
	if it.deleted {
		out["deleted"] = map[string]any{"state": "deleted"}
		return out
	}
	out["cTag"] = it.cTag()
	out["size"] = len(it.content)
	out["lastModifiedDateTime"] = it.modTime.UTC().Truncate(time.Second)
	if it.folder {
		out["folder"] = map[string]any{"childCount": len(d.children(it.id))}
	} else {
		var hash graph.QuickXor
		_, _ = hash.Write(it.content)
		out["file"] = map[string]any{
			"mimeType": "application/octet-stream",
			"hashes":   map[string]any{"quickXorHash": hash.Sum()},
		}
	}
	if it.id == "root" {
		out["root"] = map[string]any{}
	}
	return out
}

// ServeHTTP answers for every host.
func (d *oneDrive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := d.readBody(r)
	if err != nil {
		panic(http.ErrAbortHandler) // breaks the connection
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	authorization := r.Header.Get("Authorization")
	if r.Host != graphHost {
		if authorization != "" {
			d.problem("%s %s got the access token", r.Method, r.Host)
		}
	} else if authorization != "Bearer "+accessToken {
		fail(w, http.StatusUnauthorized, "InvalidAuthenticationToken")
		return
	}
	switch r.Host {
	case graphHost:
		d.serveGraph(w, r, body)
	case loginHost:
		d.serveLogin(w, r, body)
	case downloadHost:
		it := d.items[strings.TrimPrefix(r.URL.Path, "/")]
		d.downloads[d.path(it)]++
		content := slices.Clone(it.content)
		if d.damage > 0 {
			d.damage--
			content[0]++
		}
		_, _ = w.Write(content)
	case uploadHost:
		d.serveUpload(w, r, body)
	}
}

// readBody reads the request, or fails halfway if the test wants it to.
func (d *oneDrive) readBody(r *http.Request) ([]byte, error) {
	if r.Host == uploadHost && r.Method == http.MethodPut {
		d.mu.Lock()
		d.fragments++
		n, onFragment := d.fragments, d.onFragment
		d.mu.Unlock()
		if onFragment != nil && !onFragment(n) {
			_, _ = io.CopyN(io.Discard, r.Body, r.ContentLength/2)
			return nil, io.ErrUnexpectedEOF
		}
	}
	return io.ReadAll(r.Body)
}

func (d *oneDrive) serveLogin(w http.ResponseWriter, r *http.Request, body []byte) {
	form := string(body)
	switch {
	case strings.HasSuffix(r.URL.Path, "/devicecode"):
		reply(w, http.StatusOK, map[string]any{
			"device_code": "device", "user_code": "ABCD-1234", "expires_in": 60, "interval": 1,
			"verification_uri": "https://login.test/device",
		})
	case strings.Contains(form, "grant_type=refresh_token"):
		if !strings.Contains(form, "refresh_token="+refreshToken) {
			reply(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		replyToken(w)
	default:
		d.polls++
		if d.polls == 1 { // the user is still typing the code
			reply(w, http.StatusBadRequest, map[string]any{"error": "authorization_pending"})
			return
		}
		replyToken(w)
	}
}

func replyToken(w http.ResponseWriter) {
	reply(w, http.StatusOK, map[string]any{
		"access_token": accessToken, "refresh_token": refreshToken, "expires_in": 3600,
	})
}

func (d *oneDrive) serveGraph(w http.ResponseWriter, r *http.Request, body []byte) {
	p := strings.TrimPrefix(r.URL.Path, "/v1.0/me")
	switch {
	case p == "":
		reply(w, http.StatusOK, map[string]any{"id": "1", "displayName": "Ada", "userPrincipalName": "ada@example.com"})
	case p == "/drive/root/delta":
		d.serveDelta(w, r)
	case p == "/drive/root/children":
		d.serveList(w, "")
	case strings.HasPrefix(p, "/drive/root:/"):
		d.serveList(w, strings.TrimSuffix(strings.TrimPrefix(p, "/drive/root:/"), ":/children"))
	case strings.HasPrefix(p, "/drive/items/"):
		d.serveItem(w, r, strings.TrimPrefix(p, "/drive/items/"), body)
	default:
		d.unknown(w, r)
	}
}

func (d *oneDrive) unknown(w http.ResponseWriter, r *http.Request) {
	d.problem("unknown request: %s %s", r.Method, r.URL)
	fail(w, http.StatusBadRequest, "invalidRequest")
}

func (d *oneDrive) serveList(w http.ResponseWriter, p string) {
	folder := d.find(p)
	if folder == nil {
		fail(w, http.StatusNotFound, "itemNotFound")
		return
	}
	value := []map[string]any{}
	for _, it := range d.children(folder.id) {
		value = append(value, d.json(it))
	}
	reply(w, http.StatusOK, map[string]any{"value": value})
}

// serveDelta sends what changed since a token, in pages of two items.
func (d *oneDrive) serveDelta(w http.ResponseWriter, r *http.Request) {
	const pageSize = 2
	since, _ := strconv.Atoi(r.URL.Query().Get("token"))
	page := r.URL.Query().Get("page")
	rest, ok := d.pages[page]
	if !ok {
		rest = d.changes(since)
		since, page = d.seq, fmt.Sprintf("p%d", len(d.pages))
	}
	n := min(pageSize, len(rest))
	d.pages[page] = rest[n:]
	out := map[string]any{"value": rest[:n]}
	link := fmt.Sprintf("%s/me/drive/root/delta?token=%d", graphURL, since)
	if n < len(rest) {
		out["@odata.nextLink"] = link + "&page=" + page
	} else {
		out["@odata.deltaLink"] = link
	}
	reply(w, http.StatusOK, out)
}

// changes returns the items changed after since, parents first.
func (d *oneDrive) changes(since int) []map[string]any {
	var changed []*item
	for _, it := range d.items {
		if since == 0 && !it.deleted || it.seq > since {
			changed = append(changed, it)
		}
	}
	depth := func(it *item) (n int) {
		for ; it.parent != ""; it = d.items[it.parent] {
			n++
		}
		return n
	}
	slices.SortFunc(changed, func(a, b *item) int {
		return cmp.Or(cmp.Compare(depth(a), depth(b)), cmp.Compare(a.seq, b.seq))
	})
	out := []map[string]any{}
	for _, it := range changed {
		out = append(out, d.json(it))
	}
	return out
}

// serveItem answers requests for "<id>", "<id>/<action>" and
// "<folder id>:/<name>:/<action>".
func (d *oneDrive) serveItem(w http.ResponseWriter, r *http.Request, p string, body []byte) {
	if folder, rest, byName := strings.Cut(p, ":/"); byName {
		name, action, _ := strings.Cut(rest, ":/")
		d.serveNewFile(w, r, folder, name, action, body)
		return
	}
	id, action, _ := strings.Cut(p, "/")
	it := d.items[id]
	if it == nil || it.deleted {
		fail(w, http.StatusNotFound, "itemNotFound")
		return
	}
	if match := r.Header.Get("If-Match"); match != "" && match != it.cTag() {
		fail(w, http.StatusPreconditionFailed, "resourceModified")
		return
	}
	switch r.Method + " " + action {
	case "GET ":
		out := d.json(it)
		if !it.folder {
			out["@microsoft.graph.downloadUrl"] = "https://" + downloadHost + "/" + it.id
		}
		reply(w, http.StatusOK, out)
	case "DELETE ":
		d.delete(it)
		w.WriteHeader(http.StatusNoContent)
	case "PATCH ":
		d.servePatch(w, it, body)
	case "PUT content":
		d.write(it, body)
		reply(w, http.StatusOK, d.json(it))
	case "POST createUploadSession":
		d.startSession(w, &session{replaces: it.id})
	case "POST children":
		var in struct{ Name string }
		_ = json.Unmarshal(body, &in)
		if d.child(it.id, in.Name) != nil {
			fail(w, http.StatusConflict, "nameAlreadyExists")
			return
		}
		folder := d.add(it.id, in.Name)
		folder.folder = true
		reply(w, http.StatusCreated, d.json(folder))
	default:
		d.unknown(w, r)
	}
}

func (d *oneDrive) serveNewFile(w http.ResponseWriter, r *http.Request, folder, name, action string, body []byte) {
	if d.child(folder, name) != nil {
		fail(w, http.StatusConflict, "nameAlreadyExists")
		return
	}
	switch r.Method + " " + action {
	case "PUT content":
		it := d.add(folder, name)
		d.write(it, body)
		reply(w, http.StatusCreated, d.json(it))
	case "POST createUploadSession":
		d.startSession(w, &session{parent: folder, name: name})
	default:
		d.unknown(w, r)
	}
}

func (d *oneDrive) servePatch(w http.ResponseWriter, it *item, body []byte) {
	var in struct {
		Name            string
		ParentReference struct{ ID string }
		FileSystemInfo  struct{ LastModifiedDateTime time.Time }
	}
	if err := json.Unmarshal(body, &in); err != nil {
		fail(w, http.StatusBadRequest, "invalidRequest")
		return
	}
	parent, name := cmp.Or(in.ParentReference.ID, it.parent), cmp.Or(in.Name, it.name)
	if other := d.child(parent, name); other != nil && other != it {
		fail(w, http.StatusConflict, "nameAlreadyExists")
		return
	}
	it.parent, it.name = parent, name
	if date := in.FileSystemInfo.LastModifiedDateTime; !date.IsZero() {
		it.modTime = date
	}
	d.touch(it) // the real one also gives a new cTag for a new date
	reply(w, http.StatusOK, d.json(it))
}

func (d *oneDrive) startSession(w http.ResponseWriter, s *session) {
	d.sessionsStarted++
	id := strconv.Itoa(d.sessionsStarted)
	d.sessions[id] = s
	reply(w, http.StatusOK, map[string]any{"uploadUrl": "https://" + uploadHost + "/" + id})
}

func (d *oneDrive) serveUpload(w http.ResponseWriter, r *http.Request, body []byte) {
	id := strings.TrimPrefix(r.URL.Path, "/")
	s := d.sessions[id]
	if s == nil {
		fail(w, http.StatusNotFound, "itemNotFound")
		return
	}
	missing := func() map[string]any {
		return map[string]any{"nextExpectedRanges": []string{fmt.Sprintf("%d-", len(s.received))}}
	}
	switch r.Method {
	case http.MethodGet:
		reply(w, http.StatusOK, missing())
	case http.MethodDelete:
		delete(d.sessions, id)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPut:
		var first, last, size int
		if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &first, &last, &size); err != nil {
			d.unknown(w, r)
			return
		}
		if first != len(s.received) {
			fail(w, http.StatusRequestedRangeNotSatisfiable, "invalidRange")
			return
		}
		s.received = append(s.received, body...)
		if len(s.received) < size {
			reply(w, http.StatusAccepted, missing())
			return
		}
		delete(d.sessions, id)
		it := d.items[s.replaces]
		if it == nil {
			it = d.add(s.parent, s.name)
		}
		d.write(it, s.received)
		reply(w, http.StatusCreated, d.json(it))
	default:
		d.unknown(w, r)
	}
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]any{"error": map[string]any{"code": code, "message": "from the test"}})
}

// checkProblems fails the test if Syncline did something it should not.
func (d *oneDrive) checkProblems(t *testing.T) {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.problems {
		t.Error(p)
	}
}
