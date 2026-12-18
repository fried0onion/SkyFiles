package providers

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
)

func xmlEscapeString(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

type fakeDAVNode struct {
	isDir       bool
	data        []byte
	mod         time.Time
	etag        string
	contentType string
}

type fakeDAVServer struct {
	t           *testing.T
	mu          sync.Mutex
	basePrefix  string
	nodes       map[string]*fakeDAVNode
	writes      int
	ignoreRange bool
}

func fixedDAVTime() time.Time {
	return time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
}

func newFakeDAVServer(t *testing.T, basePrefix string) *fakeDAVServer {
	t.Helper()
	f := &fakeDAVServer{
		t:          t,
		basePrefix: basePrefix,
		nodes:      map[string]*fakeDAVNode{},
	}
	f.nodes[basePrefix] = &fakeDAVNode{isDir: true, mod: fixedDAVTime(), etag: `"root"`}
	return f
}

func (f *fakeDAVServer) nextETag() string {
	f.writes++
	return fmt.Sprintf(`"e%d"`, f.writes)
}

func (f *fakeDAVServer) withinBase(p string) bool {
	p = path.Clean(p)
	return p == f.basePrefix || strings.HasPrefix(p, f.basePrefix+"/")
}

func davHrefFor(p string, isDir bool) string {
	if isDir && !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return (&url.URL{Path: p}).EscapedPath()
}

func (f *fakeDAVServer) writePropfindResponse(b *strings.Builder, nodePath string, node *fakeDAVNode) {
	href := davHrefFor(nodePath, node.isDir)
	b.WriteString("<D:response><D:href>")
	b.WriteString(xmlEscapeString(href))
	b.WriteString("</D:href><D:propstat><D:prop>")
	if node.isDir {
		b.WriteString("<D:resourcetype><D:collection/></D:resourcetype>")
	} else {
		b.WriteString("<D:resourcetype/>")
		b.WriteString("<D:getcontentlength>")
		b.WriteString(strconv.Itoa(len(node.data)))
		b.WriteString("</D:getcontentlength><D:getcontenttype>")
		b.WriteString(xmlEscapeString(node.contentType))
		b.WriteString("</D:getcontenttype>")
	}
	b.WriteString("<D:getlastmodified>")
	b.WriteString(node.mod.UTC().Format(http.TimeFormat))
	b.WriteString("</D:getlastmodified><D:getetag>")
	b.WriteString(xmlEscapeString(node.etag))
	b.WriteString("</D:getetag></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>")
}

func (f *fakeDAVServer) removeTreeLocked(p string) {
	prefix := p + "/"
	for key := range f.nodes {
		if key == p || strings.HasPrefix(key, prefix) {
			delete(f.nodes, key)
		}
	}
}

func (f *fakeDAVServer) copyTreeLocked(src, dst string) {
	srcPrefix := src + "/"
	for key, node := range f.nodes {
		if key != src && !strings.HasPrefix(key, srcPrefix) {
			continue
		}
		var newKey string
		if key == src {
			newKey = dst
		} else {
			newKey = dst + "/" + strings.TrimPrefix(key, srcPrefix)
		}
		copied := *node
		copied.data = append([]byte(nil), node.data...)
		f.nodes[newKey] = &copied
	}
}

func (f *fakeDAVServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, pass, ok := r.BasicAuth()
	if !ok || user != "alice" || pass != "secret" {
		w.Header().Set("WWW-Authenticate", `Basic realm="skyfiles-test"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	p := path.Clean(r.URL.Path)
	if !f.withinBase(p) {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case "PROPFIND":
		node, exists := f.nodes[p]
		if !exists {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="utf-8"?><d:multistatus xmlns:d="DAV:">`)
		f.writePropfindResponse(&b, p, node)
		if r.Header.Get("Depth") == "1" && node.isDir {
			prefix := p + "/"
			childPaths := make([]string, 0)
			for key := range f.nodes {
				if key != p && strings.HasPrefix(key, prefix) && !strings.Contains(strings.TrimPrefix(key, prefix), "/") {
					childPaths = append(childPaths, key)
				}
			}
			sort.Strings(childPaths)
			for _, child := range childPaths {
				f.writePropfindResponse(&b, child, f.nodes[child])
			}
		}
		b.WriteString("</d:multistatus>")
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, b.String())

	case http.MethodHead:
		node, exists := f.nodes[p]
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !node.isDir {
			w.Header().Set("Content-Length", strconv.Itoa(len(node.data)))
			w.Header().Set("Content-Type", node.contentType)
		}
		w.Header().Set("Last-Modified", node.mod.UTC().Format(http.TimeFormat))
		w.Header().Set("ETag", node.etag)
		w.WriteHeader(http.StatusOK)

	case http.MethodGet:
		node, exists := f.nodes[p]
		if !exists || node.isDir {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		data := node.data
		if rangeHeader := r.Header.Get("Range"); rangeHeader != "" && !f.ignoreRange {
			if start, end, ok := parseTestRange(rangeHeader, len(data)); ok {
				if start >= len(data) {
					http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
					return
				}
				if end >= len(data) {
					end = len(data) - 1
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
				w.Header().Set("Content-Type", node.contentType)
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[start : end+1])
				return
			}
		}
		w.Header().Set("Content-Type", node.contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)

	case http.MethodPut:
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		parent := path.Dir(p)
		if parentNode, ok := f.nodes[parent]; !ok || !parentNode.isDir {
			http.Error(w, "conflict", http.StatusConflict)
			return
		}
		if existing, ok := f.nodes[p]; ok {
			if existing.isDir {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if r.Header.Get("If-None-Match") == "*" {
				http.Error(w, "precondition failed", http.StatusPreconditionFailed)
				return
			}
		}
		contentType := r.Header.Get("Content-Type")
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		_, existed := f.nodes[p]
		f.nodes[p] = &fakeDAVNode{
			data:        append([]byte(nil), data...),
			mod:         fixedDAVTime(),
			etag:        f.nextETag(),
			contentType: contentType,
		}
		if existed {
			w.WriteHeader(http.StatusNoContent)
		} else {
			w.WriteHeader(http.StatusCreated)
		}

	case "MKCOL":
		if _, exists := f.nodes[p]; exists {
			http.Error(w, "already exists", http.StatusMethodNotAllowed)
			return
		}
		parent := path.Dir(p)
		if parentNode, ok := f.nodes[parent]; !ok || !parentNode.isDir {
			http.Error(w, "conflict", http.StatusConflict)
			return
		}
		f.nodes[p] = &fakeDAVNode{isDir: true, mod: fixedDAVTime(), etag: f.nextETag()}
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		if _, exists := f.nodes[p]; !exists {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		f.removeTreeLocked(p)
		w.WriteHeader(http.StatusNoContent)

	case "MOVE", "COPY":
		srcNode, exists := f.nodes[p]
		if !exists {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("Overwrite") != "F" {
			http.Error(w, "test server requires Overwrite F", http.StatusBadRequest)
			return
		}
		if r.Method == "COPY" && r.Header.Get("Depth") != "infinity" {
			http.Error(w, "test server requires Depth infinity", http.StatusBadRequest)
			return
		}
		destRaw := r.Header.Get("Destination")
		destURL, err := url.Parse(destRaw)
		if err != nil || !destURL.IsAbs() || destURL.Host == "" {
			http.Error(w, "invalid destination", http.StatusBadRequest)
			return
		}
		dst := path.Clean(destURL.Path)
		if !f.withinBase(dst) {
			http.Error(w, "destination outside base", http.StatusBadRequest)
			return
		}
		if _, dstExists := f.nodes[dst]; dstExists {
			http.Error(w, "precondition failed", http.StatusPreconditionFailed)
			return
		}
		parent := path.Dir(dst)
		if parentNode, ok := f.nodes[parent]; !ok || !parentNode.isDir {
			http.Error(w, "conflict", http.StatusConflict)
			return
		}
		if r.Method == "MOVE" {
			f.copyTreeLocked(p, dst)
			f.removeTreeLocked(p)
		} else {
			_ = srcNode
			f.copyTreeLocked(p, dst)
		}
		w.WriteHeader(http.StatusCreated)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func parseTestRange(header string, size int) (int, int, bool) {
	if !strings.HasPrefix(header, "bytes=") || strings.Contains(header, ",") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(header, "bytes=")
	startStr, endStr, ok := strings.Cut(spec, "-")
	if !ok || startStr == "" || endStr == "" {
		return 0, 0, false
	}
	start, err1 := strconv.Atoi(startStr)
	end, err2 := strconv.Atoi(endStr)
	if err1 != nil || err2 != nil || start < 0 || end < start {
		return 0, 0, false
	}
	return start, end, true
}

func openWebDAVForTest(t *testing.T, serverURL, basePath string, username string, secrets map[string]string) Provider {
	t.Helper()
	cfg := map[string]string{"url": strings.TrimRight(serverURL, "/") + basePath}
	if username != "" {
		cfg["username"] = username
	}
	p, err := Open(model.Account{
		ID:       "acc_webdav",
		Provider: "webdav",
		Name:     "WebDAV test",
		Config:   cfg,
	}, secrets)
	if err != nil {
		t.Fatalf("Open webdav: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestWebDAVSpecAndValidation(t *testing.T) {
	spec, ok := Spec("webdav")
	if !ok {
		t.Fatal("webdav provider is not registered")
	}
	if spec.Name != "WebDAV / Nextcloud" || spec.Glyph != "server" {
		t.Fatalf("unexpected spec: %+v", spec)
	}
	fields := map[string]model.FieldSpec{}
	for _, f := range spec.Fields {
		fields[f.Key] = f
	}
	if f, ok := fields["url"]; !ok || f.Type != "url" || !f.Required {
		t.Fatalf("url field mismatch: %+v", fields["url"])
	}
	if f, ok := fields["username"]; !ok || f.Required {
		t.Fatalf("username field mismatch: %+v", fields["username"])
	}
	if f, ok := fields["password"]; !ok || !f.Secret {
		t.Fatalf("password field mismatch: %+v", fields["password"])
	}
	if len(spec.Fields) != 3 {
		t.Fatalf("expected minimal 3 fields, got %d", len(spec.Fields))
	}

	if _, err := newWebDAVProvider(model.Account{}, nil); err == nil {
		t.Fatal("expected missing URL error")
	}
	if _, err := newWebDAVProvider(model.Account{Config: map[string]string{"url": "ftp://example.com/dav"}}, nil); err == nil {
		t.Fatal("expected unsupported scheme error")
	}
	// Scheme-less URLs default to https.
	p, err := newWebDAVProvider(model.Account{Config: map[string]string{"url": "cloud.example.com/remote.php/dav/files/me/", "username": "me"}}, map[string]string{"password": "pw"})
	if err != nil {
		t.Fatalf("scheme-less URL should be accepted: %v", err)
	}
	wp := p.(*WebDAVProvider)
	if wp.baseURL.Scheme != "https" || wp.basePath != "/remote.php/dav/files/me" {
		t.Fatalf("unexpected parsed base URL: %+v", wp)
	}
}

func TestWebDAVProviderCRUD(t *testing.T) {
	base := "/remote.php/dav/files/me"
	fake := newFakeDAVServer(t, base)
	srv := httptest.NewServer(fake)
	defer srv.Close()

	p := openWebDAVForTest(t, srv.URL, base+"/", "alice", map[string]string{"password": "secret"})
	ctx := context.Background()

	label, err := p.Test(ctx)
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if label != "alice" {
		t.Fatalf("Test label = %q, want alice", label)
	}

	root, err := p.Stat(ctx, "/")
	if err != nil {
		t.Fatalf("Stat /: %v", err)
	}
	if !root.IsDir || root.Path != "/" || root.Name != "" || root.Kind != "folder" {
		t.Fatalf("unexpected root stat: %+v", root)
	}

	if err := p.Mkdir(ctx, "/Docs"); err != nil {
		t.Fatalf("Mkdir /Docs: %v", err)
	}
	docsStat, err := p.Stat(ctx, "/Docs")
	if err != nil {
		t.Fatalf("Stat /Docs: %v", err)
	}
	if !docsStat.IsDir || docsStat.Path != "/Docs" || docsStat.Name != "Docs" {
		t.Fatalf("unexpected /Docs stat: %+v", docsStat)
	}
	if err := p.Mkdir(ctx, "/Docs"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Mkdir existing: err = %v, want ErrAlreadyExists", err)
	}
	if err := p.Mkdir(ctx, "/"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Mkdir root: err = %v, want ErrAlreadyExists", err)
	}
	if err := p.Mkdir(ctx, "/Missing/Child"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Mkdir child of missing: err = %v, want ErrNotFound", err)
	}

	name := "hello #1? ü.txt"
	remoteFile := "/Docs/" + name
	first := "hello world"
	if err := p.Upload(ctx, remoteFile, strings.NewReader(first), int64(len(first)), false); err != nil {
		t.Fatalf("Upload new: %v", err)
	}
	if err := p.Upload(ctx, remoteFile, strings.NewReader("other"), 5, false); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Upload overwrite=false existing: err = %v, want ErrAlreadyExists", err)
	}
	second := "hello brave world"
	if err := p.Upload(ctx, remoteFile, strings.NewReader(second), int64(len(second)), true); err != nil {
		t.Fatalf("Upload overwrite: %v", err)
	}
	// An empty file is a valid upload too.
	if err := p.Upload(ctx, "/Docs/empty.txt", strings.NewReader(""), 0, false); err != nil {
		t.Fatalf("Upload empty: %v", err)
	}
	if err := p.Upload(ctx, "/MissingParent/file.txt", strings.NewReader("x"), 1, true); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Upload missing parent: err = %v, want ErrNotFound", err)
	}

	fileStat, err := p.Stat(ctx, remoteFile)
	if err != nil {
		t.Fatalf("Stat file: %v", err)
	}
	if fileStat.IsDir || fileStat.Size != int64(len(second)) || fileStat.Name != name || fileStat.Path != remoteFile {
		t.Fatalf("unexpected file stat: %+v", fileStat)
	}
	if fileStat.ModifiedAt == nil || !fileStat.ModifiedAt.Equal(fixedDAVTime()) {
		t.Fatalf("unexpected modified time: %v", fileStat.ModifiedAt)
	}
	if fileStat.ETag == "" || fileStat.MimeType == "" || fileStat.Kind != "text" {
		t.Fatalf("unexpected file metadata: %+v", fileStat)
	}

	entries, err := p.List(ctx, "/")
	if err != nil {
		t.Fatalf("List /: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "Docs" || !entries[0].IsDir || entries[0].Path != "/Docs" {
		t.Fatalf("unexpected root list: %+v", entries)
	}
	entries, err = p.List(ctx, "/Docs")
	if err != nil {
		t.Fatalf("List /Docs: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("List /Docs len = %d, want 2 (%+v)", len(entries), entries)
	}
	found := false
	for _, e := range entries {
		if e.Path == remoteFile && e.Name == name && !e.IsDir && e.Size == int64(len(second)) {
			found = true
		}
	}
	if !found {
		t.Fatalf("uploaded file missing from listing: %+v", entries)
	}

	got, err := p.ReadRange(ctx, remoteFile, 6, 5)
	if err != nil || string(got) != "brave" {
		t.Fatalf("ReadRange middle = %q, %v; want brave", got, err)
	}
	got, err = p.ReadRange(ctx, remoteFile, 12, 20)
	if err != nil || string(got) != "world" {
		t.Fatalf("ReadRange EOF = %q, %v; want world", got, err)
	}
	got, err = p.ReadRange(ctx, remoteFile, 0, 0)
	if err != nil || len(got) != 0 {
		t.Fatalf("ReadRange zero length = %q, %v; want empty", got, err)
	}
	got, err = p.ReadRange(ctx, remoteFile, 100, 5)
	if err != nil || len(got) != 0 {
		t.Fatalf("ReadRange past EOF = %q, %v; want empty", got, err)
	}

	if err := p.Copy(ctx, remoteFile, "/Docs/copy.txt"); err != nil {
		t.Fatalf("Copy file: %v", err)
	}
	copied, err := p.Stat(ctx, "/Docs/copy.txt")
	if err != nil || copied.Size != int64(len(second)) {
		t.Fatalf("Stat copied file = %+v, %v", copied, err)
	}
	if err := p.Copy(ctx, remoteFile, "/Docs/copy.txt"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Copy onto existing: err = %v, want ErrAlreadyExists", err)
	}
	// Copying a directory recursively is handled by the server via Depth infinity.
	if err := p.Copy(ctx, "/Docs", "/DocsCopy"); err != nil {
		t.Fatalf("Copy dir: %v", err)
	}
	dirCopyStat, err := p.Stat(ctx, "/DocsCopy")
	if err != nil || !dirCopyStat.IsDir {
		t.Fatalf("Stat copied dir = %+v, %v", dirCopyStat, err)
	}
	if copiedFile, err := p.Stat(ctx, "/DocsCopy/"+name); err != nil || copiedFile.Size != int64(len(second)) {
		t.Fatalf("Stat file in copied dir = %+v, %v", copiedFile, err)
	}

	if err := p.Move(ctx, "/Docs/copy.txt", "/Docs/moved.txt"); err != nil {
		t.Fatalf("Move file: %v", err)
	}
	if _, err := p.Stat(ctx, "/Docs/copy.txt"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Stat moved-away file: err = %v, want ErrNotFound", err)
	}
	moved, err := p.Stat(ctx, "/Docs/moved.txt")
	if err != nil || moved.Size != int64(len(second)) {
		t.Fatalf("Stat moved file = %+v, %v", moved, err)
	}
	if err := p.Move(ctx, "/Docs/moved.txt", "/DocsCopy/"+name); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Move onto existing: err = %v, want ErrAlreadyExists", err)
	}
	if err := p.Move(ctx, "/Docs", "/DocsMoved"); err != nil {
		t.Fatalf("Move dir: %v", err)
	}
	if stat, err := p.Stat(ctx, "/DocsMoved/"+name); err != nil || stat.Size != int64(len(second)) {
		t.Fatalf("Stat file in moved dir = %+v, %v", stat, err)
	}
	if _, err := p.Stat(ctx, "/Docs"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Stat moved-away dir: err = %v, want ErrNotFound", err)
	}

	if err := p.Delete(ctx, "/DocsMoved/moved.txt"); err != nil {
		t.Fatalf("Delete file: %v", err)
	}
	if err := p.Delete(ctx, "/DocsMoved/moved.txt"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Delete missing file: err = %v, want ErrNotFound", err)
	}
	if err := p.Delete(ctx, "/DocsMoved"); err != nil {
		t.Fatalf("Delete dir recursively: %v", err)
	}
	if _, err := p.Stat(ctx, "/DocsMoved"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Stat deleted dir: err = %v, want ErrNotFound", err)
	}
	if err := p.Delete(ctx, "/"); !errors.Is(err, model.ErrNotSupported) {
		t.Fatalf("Delete root: err = %v, want ErrNotSupported", err)
	}
	if err := p.Upload(ctx, "/", strings.NewReader("x"), 1, true); !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("Upload root: err = %v, want ErrInvalidPath", err)
	}
	if err := p.Move(ctx, "/", "/x"); !errors.Is(err, model.ErrNotSupported) {
		t.Fatalf("Move root: err = %v, want ErrNotSupported", err)
	}
	if err := p.Copy(ctx, "/x", "/"); !errors.Is(err, model.ErrNotSupported) {
		t.Fatalf("Copy to root: err = %v, want ErrNotSupported", err)
	}

	quota, err := p.Quota(ctx)
	if err != nil || quota.Used != -1 || quota.Total != 0 {
		t.Fatalf("Quota = %+v, %v; want {-1,0}, nil", quota, err)
	}
	if _, err := p.Search(ctx, "/", "hello", 10); !errors.Is(err, model.ErrNotSupported) {
		t.Fatalf("Search err = %v, want ErrNotSupported", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestWebDAVNamespacesAndHrefMapping(t *testing.T) {
	body := `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:lp1="DAV:">
  <D:response>
    <D:href>https://dav.example.test/remote.php/dav/files/me/</D:href>
    <D:propstat>
      <D:prop>
        <D:resourcetype><D:collection/></D:resourcetype>
        <D:getlastmodified>Mon, 02 Jan 2006 15:04:05 GMT</D:getlastmodified>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
  <D:response>
    <lp1:href>/remote.php/dav/files/me/Reports%20%26%20Data/</lp1:href>
    <lp1:propstat>
      <lp1:prop>
        <lp1:resourcetype><lp1:collection/></lp1:resourcetype>
      </lp1:prop>
      <lp1:status>HTTP/1.1 200 OK</lp1:status>
    </lp1:propstat>
  </D:response>
  <D:response>
    <D:href>https://dav.example.test/remote.php/dav/files/me/Reports%20%26%20Data/Q1%20review.txt</D:href>
    <D:propstat>
      <D:prop>
        <D:resourcetype/>
        <D:getcontentlength>42</D:getcontentlength>
        <D:getcontenttype>text/plain; charset=utf-8</D:getcontenttype>
        <D:getetag>&quot;abc&quot;</D:getetag>
        <D:getlastmodified>Mon, 02 Jan 2006 15:04:05 GMT</D:getlastmodified>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" {
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Depth") != "1" {
			http.Error(w, "unexpected depth", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	p := openWebDAVForTest(t, srv.URL, "/remote.php/dav/files/me/", "alice", map[string]string{"password": "secret"})
	entries, err := p.List(context.Background(), "/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("List len = %d, want 2: %+v", len(entries), entries)
	}
	byPath := map[string]model.RemoteFile{}
	for _, e := range entries {
		byPath[e.Path] = e
	}
	dir, ok := byPath["/Reports & Data"]
	if !ok || !dir.IsDir || dir.Name != "Reports & Data" || dir.Kind != "folder" {
		t.Fatalf("dir entry mismatch: %+v (all=%+v)", dir, entries)
	}
	file, ok := byPath["/Reports & Data/Q1 review.txt"]
	if !ok {
		t.Fatalf("file entry missing: %+v", entries)
	}
	if file.IsDir || file.Size != 42 || file.Name != "Q1 review.txt" {
		t.Fatalf("file metadata mismatch: %+v", file)
	}
	if file.MimeType != "text/plain; charset=utf-8" || file.ETag != `"abc"` || file.Kind != "text" {
		t.Fatalf("file props mismatch: %+v", file)
	}
	if file.ModifiedAt == nil || file.ModifiedAt.UTC().Format(time.RFC3339) != "2006-01-02T15:04:05Z" {
		t.Fatalf("file modified time = %v", file.ModifiedAt)
	}
}

func TestWebDAVReadRange200SlicingAndBearerToken(t *testing.T) {
	var gotAuth, gotRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotRange = r.Header.Get("Range")
		// Deliberately ignore Range and return the complete representation.
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "abcdefghij")
	}))
	defer srv.Close()

	p := openWebDAVForTest(t, srv.URL, "/dav/", "", map[string]string{"token": "bearer-token-123"})
	data, err := p.ReadRange(context.Background(), "/file.txt", 2, 3)
	if err != nil {
		t.Fatalf("ReadRange: %v", err)
	}
	if string(data) != "cde" {
		t.Fatalf("ReadRange = %q, want cde", data)
	}
	if gotAuth != "Bearer bearer-token-123" {
		t.Fatalf("Authorization = %q, want bearer token", gotAuth)
	}
	if gotRange != "bytes=2-4" {
		t.Fatalf("Range = %q, want bytes=2-4", gotRange)
	}
	data, err = p.ReadRange(context.Background(), "/file.txt", 8, 5)
	if err != nil || string(data) != "ij" {
		t.Fatalf("ReadRange clip = %q, %v; want ij", data, err)
	}
}

func TestWebDAVErrorMapping(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			switch {
			case strings.HasPrefix(r.URL.Path, "/dav/unauth"):
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			case strings.HasSuffix(r.URL.Path, "/private"):
				http.Error(w, "forbidden", http.StatusForbidden)
			case strings.HasSuffix(r.URL.Path, "/unavailable"):
				http.Error(w, "busy", http.StatusServiceUnavailable)
			default:
				http.Error(w, "not found", http.StatusNotFound)
			}
		case http.MethodGet:
			switch {
			case strings.HasSuffix(r.URL.Path, "/missing.bin"):
				http.Error(w, "not found", http.StatusNotFound)
			case strings.HasSuffix(r.URL.Path, "/locked.bin"):
				http.Error(w, "locked", http.StatusLocked)
			default:
				http.Error(w, "not found", http.StatusNotFound)
			}
		case http.MethodPut:
			switch {
			case strings.HasSuffix(r.URL.Path, "/full.bin"):
				http.Error(w, "full", http.StatusInsufficientStorage)
			case strings.HasSuffix(r.URL.Path, "/locked.bin"):
				http.Error(w, "locked", http.StatusLocked)
			case strings.HasSuffix(r.URL.Path, "/missing-parent/file.txt"):
				http.Error(w, "conflict", http.StatusConflict)
			default:
				w.WriteHeader(http.StatusCreated)
			}
		case "COPY":
			http.Error(w, "precondition failed", http.StatusPreconditionFailed)
		case "MOVE":
			http.Error(w, "conflict", http.StatusConflict)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	ctx := context.Background()
	unauth := openWebDAVForTest(t, srv.URL, "/dav/unauth/", "alice", map[string]string{"password": "secret"})
	if _, err := unauth.Test(ctx); !errors.Is(err, model.ErrAuth) {
		t.Fatalf("Test 401: err = %v, want ErrAuth", err)
	}

	p := openWebDAVForTest(t, srv.URL, "/dav/", "alice", map[string]string{"password": "secret"})
	if _, err := p.List(ctx, "/private"); !errors.Is(err, model.ErrPermission) {
		t.Fatalf("List 403: err = %v, want ErrPermission", err)
	}
	if _, err := p.List(ctx, "/unavailable"); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("List 503: err = %v, want ErrUnavailable", err)
	}
	if _, err := p.ReadRange(ctx, "/missing.bin", 0, 4); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("ReadRange 404: err = %v, want ErrNotFound", err)
	}
	if _, err := p.ReadRange(ctx, "/locked.bin", 0, 4); !errors.Is(err, model.ErrLocked) {
		t.Fatalf("ReadRange 423: err = %v, want ErrLocked", err)
	}
	if err := p.Upload(ctx, "/full.bin", strings.NewReader("x"), 1, true); !errors.Is(err, model.ErrInsufficientStorage) {
		t.Fatalf("Upload 507: err = %v, want ErrInsufficientStorage", err)
	}
	err := p.Upload(ctx, "/locked.bin", strings.NewReader("x"), 1, true)
	if !errors.Is(err, model.ErrLocked) {
		t.Fatalf("Upload 423: err = %v, want ErrLocked", err)
	}
	var lockedErr *model.LockedError
	if errors.As(err, &lockedErr) {
		t.Fatalf("423 should be a simple wrapped error, got LockedError: %v", err)
	}
	if err := p.Upload(ctx, "/missing-parent/file.txt", strings.NewReader("x"), 1, true); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Upload 409: err = %v, want ErrNotFound", err)
	}
	if err := p.Copy(ctx, "/a", "/b"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("Copy 412: err = %v, want ErrAlreadyExists", err)
	}
	if err := p.Move(ctx, "/a", "/b"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Move 409: err = %v, want ErrNotFound", err)
	}
}

func TestWebDAVBasePathEscaping(t *testing.T) {
	wp := &WebDAVProvider{
		baseURL:         mustURL(t, "https://example.com/dav%20root/"),
		basePath:        "/dav root",
		baseEscapedPath: "/dav%20root",
	}
	u := wp.buildURL("/A b/c+d?#.txt", "a=1")
	if got := u.String(); got != "https://example.com/dav%20root/A%20b/c%2Bd%3F%23.txt?a=1" && got != "https://example.com/dav%20root/A%20b/c+d%3F%23.txt?a=1" {
		t.Fatalf("unexpected escaped URL: %s", got)
	}
	if u.Path != "/dav root/A b/c+d?#.txt" {
		t.Fatalf("unexpected decoded path: %q", u.Path)
	}
	remote, err := wp.hrefToRemote("https://example.com/dav%20root/A%20b/c%2Bd.txt")
	if err != nil || remote != "/A b/c+d.txt" {
		t.Fatalf("hrefToRemote absolute = %q, %v", remote, err)
	}
	remote, err = wp.hrefToRemote("/dav%20root/A%20b/c%2Bd.txt")
	if err != nil || remote != "/A b/c+d.txt" {
		t.Fatalf("hrefToRemote relative = %q, %v", remote, err)
	}
	remote, err = wp.hrefToRemote("/dav%20root/")
	if err != nil || remote != "/" {
		t.Fatalf("hrefToRemote base root = %q, %v", remote, err)
	}
	rootURL := wp.buildURL("/", "")
	if got := rootURL.String(); got != "https://example.com/dav%20root/" {
		t.Fatalf("root URL = %s, want configured trailing slash preserved", got)
	}
	childURL := wp.buildURL("/a", "")
	if got := childURL.String(); got != "https://example.com/dav%20root/a" {
		t.Fatalf("child URL = %s", got)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return u
}
