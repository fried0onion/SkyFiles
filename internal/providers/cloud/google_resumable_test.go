package cloud

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

func testSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}

func testMD5Hex(data []byte) string {
	sum := md5.Sum(data)
	return fmt.Sprintf("%x", sum)
}

func withGoogleUploadChunkSize(t *testing.T, n int64) {
	t.Helper()
	old := googleUploadChunkSize
	googleUploadChunkSize = n
	t.Cleanup(func() { googleUploadChunkSize = old })
}

// newGoogleTestProviderAt is like newGoogleTestProvider but also returns the
// fake server base URL so tests can build absolute session URIs.
func newGoogleTestProviderAt(t *testing.T, handler http.Handler) (*GoogleDrive, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	oldAPI, oldUpload, oldTok := googleAPIBase, googleUploadBase, googleTokenURL
	googleAPIBase = srv.URL + "/drive/v3"
	googleUploadBase = srv.URL + "/upload/drive/v3"
	googleTokenURL = srv.URL + "/token"
	t.Cleanup(func() { googleAPIBase, googleUploadBase, googleTokenURL = oldAPI, oldUpload, oldTok })
	p, err := newGoogleDrive(testAccount("gdrive", map[string]string{"client_id": "cid"}), map[string]string{"client_secret": "sec", "refresh_token": "ref"})
	if err != nil {
		t.Fatal(err)
	}
	gd := p.(*GoogleDrive)
	gd.ts.accessToken = "tok"
	gd.ts.expiry = time.Now().Add(time.Hour)
	return gd, srv.URL
}

type fakeGoogleSession struct {
	id            string
	fileID        string
	name          string
	mimeType      string
	parentID      string
	total         int64
	data          []byte
	acked         int64
	chunks        []string
	statusQueries int
	zeroUploads   int
	completed     bool
	failedOnce    bool
}

type fakeGoogleUpload struct {
	t                    *testing.T
	files                map[string]map[string]any
	sessions             map[string]*fakeGoogleSession
	nextSession          int
	nextFileID           string
	initMethods          []string
	initPaths            []string
	initQueries          []string
	initMetas            []map[string]any
	initHeaders          []http.Header
	metaFields           []string
	deletedIDs           []string
	totalStatusQueries   int
	missingSessionPuts   int
	completeMD5Override  string
	completeSizeOverride *int64
	failChunkAt          int64
}

func newFakeGoogleUpload(t *testing.T) *fakeGoogleUpload {
	t.Helper()
	return &fakeGoogleUpload{
		t:           t,
		files:       map[string]map[string]any{},
		sessions:    map[string]*fakeGoogleSession{},
		failChunkAt: -1,
	}
}

func (f *fakeGoogleUpload) seed(id, name, mime string, content []byte, parent string) {
	f.files[id] = map[string]any{
		"id":           id,
		"name":         name,
		"mimeType":     mime,
		"size":         strconv.FormatInt(int64(len(content)), 10),
		"md5Checksum":  testMD5Hex(content),
		"modifiedTime": "2026-01-02T03:04:05Z",
		"createdTime":  "2026-01-02T03:04:05Z",
		"parents":      []string{parent},
	}
}

func fakeListExactName(q string) string {
	const marker = "name = '"
	i := strings.Index(q, marker)
	if i < 0 {
		return ""
	}
	rest := q[i+len(marker):]
	j := strings.Index(rest, "'")
	if j < 0 {
		return ""
	}
	return rest[:j]
}

func writeFakeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeGoogleUpload) finishSession(s *fakeGoogleSession) {
	size := s.total
	if f.completeSizeOverride != nil {
		size = *f.completeSizeOverride
	}
	md5sum := testMD5Hex(s.data)
	if f.completeMD5Override != "" {
		md5sum = f.completeMD5Override
	}
	mimeType := s.mimeType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	parentID := s.parentID
	if parentID == "" {
		parentID = "root"
	}
	f.files[s.fileID] = map[string]any{
		"id":           s.fileID,
		"name":         s.name,
		"mimeType":     mimeType,
		"size":         strconv.FormatInt(size, 10),
		"md5Checksum":  md5sum,
		"modifiedTime": "2026-01-02T03:04:05Z",
		"createdTime":  "2026-01-02T03:04:05Z",
		"parents":      []string{parentID},
	}
}

func (f *fakeGoogleUpload) handleList(w http.ResponseWriter, r *http.Request) {
	name := fakeListExactName(r.URL.Query().Get("q"))
	files := []map[string]any{}
	for _, m := range f.files {
		if name != "" {
			if n, _ := m["name"].(string); n != name {
				continue
			}
		}
		files = append(files, m)
	}
	writeFakeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (f *fakeGoogleUpload) handleGetMeta(w http.ResponseWriter, r *http.Request, id string) {
	f.metaFields = append(f.metaFields, r.URL.Query().Get("fields"))
	m, ok := f.files[id]
	if !ok {
		writeFakeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"message": "not found"}})
		return
	}
	writeFakeJSON(w, http.StatusOK, m)
}

func (f *fakeGoogleUpload) handleInit(w http.ResponseWriter, r *http.Request, isNew bool, updateID string) {
	var meta map[string]any
	_ = json.NewDecoder(r.Body).Decode(&meta)
	f.initMethods = append(f.initMethods, r.Method)
	f.initPaths = append(f.initPaths, r.URL.Path)
	f.initQueries = append(f.initQueries, r.URL.RawQuery)
	f.initMetas = append(f.initMetas, meta)
	f.initHeaders = append(f.initHeaders, r.Header.Clone())

	f.nextSession++
	sid := fmt.Sprintf("s%d", f.nextSession)
	fileID := f.nextFileID
	if !isNew {
		fileID = updateID
	}
	if fileID == "" {
		fileID = "file-" + sid
	}
	name, _ := meta["name"].(string)
	parentID := "root"
	if p, ok := meta["parents"].([]any); ok && len(p) > 0 {
		if s, ok := p[0].(string); ok {
			parentID = s
		}
	}
	total, _ := strconv.ParseInt(r.Header.Get("X-Upload-Content-Length"), 10, 64)
	s := &fakeGoogleSession{
		id:       sid,
		fileID:   fileID,
		name:     name,
		mimeType: r.Header.Get("X-Upload-Content-Type"),
		parentID: parentID,
		total:    total,
		data:     make([]byte, total),
	}
	if !isNew {
		if existing, ok := f.files[fileID]; ok {
			if s.name == "" {
				s.name, _ = existing["name"].(string)
			}
			if parents, ok := existing["parents"].([]string); ok && len(parents) > 0 {
				s.parentID = parents[0]
			}
		}
	}
	f.sessions[sid] = s
	w.Header().Set("Location", "/upload/session/"+sid)
	writeFakeJSON(w, http.StatusOK, map[string]any{})
}

func (f *fakeGoogleUpload) handlePut(w http.ResponseWriter, r *http.Request, sid string) {
	s, ok := f.sessions[sid]
	if !ok {
		f.missingSessionPuts++
		writeFakeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"message": "session not found"}})
		return
	}
	cr := r.Header.Get("Content-Range")
	if strings.HasPrefix(cr, "bytes */") {
		if s.total == 0 {
			s.zeroUploads++
			s.chunks = append(s.chunks, cr)
			s.completed = true
			f.finishSession(s)
			writeFakeJSON(w, http.StatusOK, map[string]any{"id": s.fileID})
			return
		}
		f.totalStatusQueries++
		s.statusQueries++
		if s.completed {
			writeFakeJSON(w, http.StatusOK, map[string]any{"id": s.fileID})
			return
		}
		if s.acked > 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", s.acked-1))
		}
		w.WriteHeader(googleHTTPResumeIncomplete)
		return
	}
	var start, end, total int64
	if _, err := fmt.Sscanf(cr, "bytes %d-%d/%d", &start, &end, &total); err != nil {
		http.Error(w, "bad Content-Range", http.StatusBadRequest)
		return
	}
	body, _ := io.ReadAll(r.Body)
	if int64(len(body)) != end-start+1 {
		http.Error(w, fmt.Sprintf("bad chunk body len %d for %d-%d", len(body), start, end), http.StatusBadRequest)
		return
	}
	if start < 0 || end >= int64(len(s.data)) {
		http.Error(w, "chunk out of bounds", http.StatusBadRequest)
		return
	}
	s.chunks = append(s.chunks, cr)
	copy(s.data[start:end+1], body)
	if end+1 > s.acked {
		s.acked = end + 1
	}
	if f.failChunkAt >= 0 && start == f.failChunkAt && !s.failedOnce {
		// Simulate an ambiguous failure: bytes were stored but the response failed.
		s.failedOnce = true
		writeFakeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": "transient failure"}})
		return
	}
	if end+1 >= s.total {
		s.completed = true
		f.finishSession(s)
		writeFakeJSON(w, http.StatusOK, map[string]any{"id": s.fileID})
		return
	}
	w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", end))
	w.WriteHeader(googleHTTPResumeIncomplete)
}

func (f *fakeGoogleUpload) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && p == "/drive/v3/files":
			f.handleList(w, r)
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/drive/v3/files/"):
			f.handleGetMeta(w, r, strings.TrimPrefix(p, "/drive/v3/files/"))
		case r.Method == http.MethodDelete && strings.HasPrefix(p, "/drive/v3/files/"):
			id := strings.TrimPrefix(p, "/drive/v3/files/")
			f.deletedIDs = append(f.deletedIDs, id)
			delete(f.files, id)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && p == "/upload/drive/v3/files":
			f.handleInit(w, r, true, "")
		case r.Method == http.MethodPatch && strings.HasPrefix(p, "/upload/drive/v3/files/"):
			f.handleInit(w, r, false, strings.TrimPrefix(p, "/upload/drive/v3/files/"))
		case r.Method == http.MethodPut && strings.HasPrefix(p, "/upload/session/"):
			f.handlePut(w, r, strings.TrimPrefix(p, "/upload/session/"))
		default:
			http.NotFound(w, r)
		}
	})
}

func TestGoogleResumableNewFileUpload(t *testing.T) {
	withGoogleUploadChunkSize(t, 8)
	fake := newFakeGoogleUpload(t)
	fake.nextFileID = "file-new"
	gd, _ := newGoogleTestProviderAt(t, fake.handler())

	data := []byte("0123456789abcdefghij") // 20 bytes
	var checkpoints [][]byte
	var progress []int64
	res, err := gd.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:   "/new.bin",
		Size:   int64(len(data)),
		SHA256: testSHA256(data),
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
		OnProgress: func(done int64) { progress = append(progress, done) },
	})
	if err != nil {
		t.Fatalf("ResumableUpload: %v", err)
	}
	if res == nil || !res.Verified || res.Verification != "size+md5" {
		t.Fatalf("result = %+v", res)
	}
	if res.Resumed {
		t.Fatalf("Resumed = true for fresh upload")
	}
	if res.File.Path != "/new.bin" || res.File.Name != "new.bin" || res.File.AccountID != "acc_test" || res.File.AccountName != "gdrive" || res.File.Provider != "gdrive" {
		t.Fatalf("File = %+v", res.File)
	}
	wantMD5 := testMD5Hex(data)
	if res.Checksum.Size != 20 || res.Checksum.MD5 != wantMD5 || res.Checksum.ETag != wantMD5 {
		t.Fatalf("Checksum = %+v, want md5 %s", res.Checksum, wantMD5)
	}

	if len(fake.initMethods) != 1 || fake.initMethods[0] != http.MethodPost || fake.initPaths[0] != "/upload/drive/v3/files" {
		t.Fatalf("init requests = %v %v", fake.initMethods, fake.initPaths)
	}
	q := fake.initQueries[0]
	if !strings.Contains(q, "uploadType=resumable") || !strings.Contains(q, "supportsAllDrives=true") {
		t.Fatalf("init query = %q", q)
	}
	h := fake.initHeaders[0]
	if h.Get("X-Upload-Content-Length") != "20" {
		t.Fatalf("X-Upload-Content-Length = %q", h.Get("X-Upload-Content-Length"))
	}
	if h.Get("X-Upload-Content-Type") == "" {
		t.Fatalf("missing X-Upload-Content-Type")
	}
	if !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Fatalf("init Content-Type = %q", h.Get("Content-Type"))
	}
	meta := fake.initMetas[0]
	if meta["name"] != "new.bin" {
		t.Fatalf("init metadata name = %v", meta["name"])
	}
	parents, _ := meta["parents"].([]any)
	if len(parents) != 1 || parents[0] != "root" {
		t.Fatalf("init metadata parents = %v", meta["parents"])
	}

	s := fake.sessions["s1"]
	if s == nil || !s.completed {
		t.Fatalf("session = %+v", s)
	}
	wantChunks := []string{"bytes 0-7/20", "bytes 8-15/20", "bytes 16-19/20"}
	if fmt.Sprint(s.chunks) != fmt.Sprint(wantChunks) {
		t.Fatalf("chunks = %v, want %v", s.chunks, wantChunks)
	}
	if !bytes.Equal(s.data, data) {
		t.Fatalf("server data = %q, want %q", s.data, data)
	}
	if len(checkpoints) != 4 {
		t.Fatalf("OnCheckpoint calls = %d, want 4", len(checkpoints))
	}
	var cp googleUploadCheckpoint
	if err := json.Unmarshal(checkpoints[0], &cp); err != nil {
		t.Fatalf("checkpoint json: %v", err)
	}
	if cp.Version != 1 || cp.Path != "/new.bin" || cp.Size != 20 || cp.SHA256 != testSHA256(data) || cp.IsUpdate {
		t.Fatalf("checkpoint = %+v", cp)
	}
	if !strings.HasSuffix(cp.SessionURI, "/upload/session/s1") {
		t.Fatalf("checkpoint SessionURI = %q", cp.SessionURI)
	}
	if fmt.Sprint(progress) != fmt.Sprint([]int64{8, 16, 20}) {
		t.Fatalf("progress = %v, want [8 16 20]", progress)
	}
	foundMD5Field := false
	for _, fields := range fake.metaFields {
		if strings.Contains(fields, "md5Checksum") && strings.Contains(fields, "size") {
			foundMD5Field = true
		}
	}
	if !foundMD5Field {
		t.Fatalf("verification metadata fields = %v", fake.metaFields)
	}
}

func TestGoogleResumableUpdateExisting(t *testing.T) {
	withGoogleUploadChunkSize(t, 8)
	fake := newFakeGoogleUpload(t)
	fake.seed("file-upd", "existing.txt", "text/plain", []byte("old!!"), "root")
	gd, _ := newGoogleTestProviderAt(t, fake.handler())

	data := []byte("updated-content-123") // 19 bytes
	res, err := gd.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:      "/existing.txt",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    testSHA256(data),
	})
	if err != nil {
		t.Fatalf("ResumableUpload update: %v", err)
	}
	if !res.Verified || res.Verification != "size+md5" || res.File.Path != "/existing.txt" || res.Checksum.MD5 != testMD5Hex(data) {
		t.Fatalf("result = %+v", res)
	}
	if len(fake.initMethods) != 1 || fake.initMethods[0] != http.MethodPatch || fake.initPaths[0] != "/upload/drive/v3/files/file-upd" {
		t.Fatalf("init requests = %v %v", fake.initMethods, fake.initPaths)
	}
	if q := fake.initQueries[0]; !strings.Contains(q, "uploadType=resumable") || !strings.Contains(q, "supportsAllDrives=true") {
		t.Fatalf("init query = %q", q)
	}
	if fake.initMetas[0]["name"] != "existing.txt" {
		t.Fatalf("update metadata = %v", fake.initMetas[0])
	}
	s := fake.sessions["s1"]
	if s == nil || s.fileID != "file-upd" || !s.completed || !bytes.Equal(s.data, data) {
		t.Fatalf("session = %+v", s)
	}
	if got := fake.files["file-upd"]; got == nil || got["size"] != strconv.Itoa(len(data)) || got["md5Checksum"] != testMD5Hex(data) {
		t.Fatalf("updated metadata = %v", got)
	}
}

func TestGoogleResumableExistingConflicts(t *testing.T) {
	data := []byte("fresh")
	ctx := context.Background()

	t.Run("overwrite false", func(t *testing.T) {
		fake := newFakeGoogleUpload(t)
		fake.seed("file-upd", "existing.txt", "text/plain", []byte("old!!"), "root")
		gd, _ := newGoogleTestProviderAt(t, fake.handler())
		_, err := gd.ResumableUpload(ctx, bytes.NewReader(data), providers.ResumableUploadOptions{
			Path: "/existing.txt", Size: int64(len(data)), Overwrite: false, SHA256: testSHA256(data),
		})
		if !errors.Is(err, model.ErrAlreadyExists) {
			t.Fatalf("err = %v, want ErrAlreadyExists", err)
		}
		if len(fake.initMethods) != 0 {
			t.Fatalf("session was initiated despite conflict: %v", fake.initMethods)
		}
	})

	t.Run("existing directory", func(t *testing.T) {
		fake := newFakeGoogleUpload(t)
		fake.seed("dir1", "Docs", googleFolderMime, nil, "root")
		gd, _ := newGoogleTestProviderAt(t, fake.handler())
		_, err := gd.ResumableUpload(ctx, bytes.NewReader(data), providers.ResumableUploadOptions{
			Path: "/Docs", Size: int64(len(data)), Overwrite: true, SHA256: testSHA256(data),
		})
		if !errors.Is(err, model.ErrAlreadyExists) {
			t.Fatalf("err = %v, want ErrAlreadyExists", err)
		}
		if len(fake.initMethods) != 0 {
			t.Fatalf("session was initiated despite directory conflict: %v", fake.initMethods)
		}
	})

	t.Run("missing parent", func(t *testing.T) {
		fake := newFakeGoogleUpload(t)
		gd, _ := newGoogleTestProviderAt(t, fake.handler())
		_, err := gd.ResumableUpload(ctx, bytes.NewReader(data), providers.ResumableUploadOptions{
			Path: "/Missing/file.txt", Size: int64(len(data)), Overwrite: false, SHA256: testSHA256(data),
		})
		if !errors.Is(err, model.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if len(fake.initMethods) != 0 {
			t.Fatalf("session was initiated with missing parent: %v", fake.initMethods)
		}
	})
}

func TestGoogleResumableResumeFromCheckpoint(t *testing.T) {
	withGoogleUploadChunkSize(t, 8)
	fake := newFakeGoogleUpload(t)
	fake.nextFileID = "file-res"
	gd, _ := newGoogleTestProviderAt(t, fake.handler())
	data := []byte("resume-me-0123456789") // 20 bytes
	opts := providers.ResumableUploadOptions{
		Path:   "/res.bin",
		Size:   int64(len(data)),
		SHA256: testSHA256(data),
	}

	// First run stops because OnCheckpoint fails after the first chunk.
	var checkpoint []byte
	calls := 0
	first := opts
	first.OnCheckpoint = func(cp []byte) error {
		calls++
		if calls == 2 {
			return errors.New("checkpoint store unavailable")
		}
		checkpoint = append([]byte(nil), cp...)
		return nil
	}
	if _, err := gd.ResumableUpload(context.Background(), bytes.NewReader(data), first); err == nil || !strings.Contains(err.Error(), "checkpoint store unavailable") {
		t.Fatalf("first run err = %v", err)
	}
	s := fake.sessions["s1"]
	if s == nil || fmt.Sprint(s.chunks) != fmt.Sprint([]string{"bytes 0-7/20"}) {
		t.Fatalf("after first run session = %+v", s)
	}
	if len(checkpoint) == 0 {
		t.Fatal("no checkpoint captured")
	}

	// Second run must query status and upload only the remaining bytes.
	second := opts
	second.Checkpoint = checkpoint
	var resumedCheckpoints int
	second.OnCheckpoint = func(cp []byte) error {
		resumedCheckpoints++
		return nil
	}
	res, err := gd.ResumableUpload(context.Background(), bytes.NewReader(data), second)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if !res.Resumed || !res.Verified || res.Verification != "size+md5" || res.File.Path != "/res.bin" {
		t.Fatalf("result = %+v", res)
	}
	if len(fake.initMethods) != 1 {
		t.Fatalf("session initiated %d times, want 1", len(fake.initMethods))
	}
	if s.statusQueries != 1 || fake.totalStatusQueries != 1 {
		t.Fatalf("status queries = session %d total %d", s.statusQueries, fake.totalStatusQueries)
	}
	wantChunks := []string{"bytes 0-7/20", "bytes 8-15/20", "bytes 16-19/20"}
	if fmt.Sprint(s.chunks) != fmt.Sprint(wantChunks) {
		t.Fatalf("chunks = %v, want %v (remaining bytes only)", s.chunks, wantChunks)
	}
	if !bytes.Equal(s.data, data) || !res.Verified {
		t.Fatalf("data = %q verified=%v", s.data, res.Verified)
	}
	if resumedCheckpoints != 2 { // chunk 2 + final chunk
		t.Fatalf("resumed OnCheckpoint calls = %d, want 2", resumedCheckpoints)
	}
}

func TestGoogleResumableExpiredSessionStartsFresh(t *testing.T) {
	withGoogleUploadChunkSize(t, 8)
	fake := newFakeGoogleUpload(t)
	fake.nextFileID = "file-fresh"
	gd, baseURL := newGoogleTestProviderAt(t, fake.handler())
	data := []byte("expired-session-data") // 20 bytes
	cpBytes, _ := json.Marshal(googleUploadCheckpoint{
		Version:    1,
		Path:       "/expired.bin",
		Size:       int64(len(data)),
		SHA256:     testSHA256(data),
		SessionURI: baseURL + "/upload/session/expired",
		IsUpdate:   false,
	})

	res, err := gd.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:       "/expired.bin",
		Size:       int64(len(data)),
		SHA256:     testSHA256(data),
		Checkpoint: cpBytes,
	})
	if err != nil {
		t.Fatalf("ResumableUpload: %v", err)
	}
	if res.Resumed {
		t.Fatalf("Resumed = true, want false after expired session")
	}
	if !res.Verified || res.File.Path != "/expired.bin" {
		t.Fatalf("result = %+v", res)
	}
	if fake.missingSessionPuts != 1 {
		t.Fatalf("missing session status probes = %d, want 1", fake.missingSessionPuts)
	}
	if len(fake.initMethods) != 1 || fake.initMethods[0] != http.MethodPost {
		t.Fatalf("init requests = %v", fake.initMethods)
	}
	s := fake.sessions["s1"]
	if s == nil || !s.completed || len(s.chunks) != 3 {
		t.Fatalf("fresh session = %+v", s)
	}

	// A checkpoint whose SHA256 does not match must be discarded without probing.
	fake2 := newFakeGoogleUpload(t)
	fake2.nextFileID = "file-wrongsha"
	gd2, baseURL2 := newGoogleTestProviderAt(t, fake2.handler())
	badCP, _ := json.Marshal(googleUploadCheckpoint{
		Version:    1,
		Path:       "/wrong.bin",
		Size:       int64(len(data)),
		SHA256:     strings.Repeat("0", 64),
		SessionURI: baseURL2 + "/upload/session/stale",
	})
	res2, err := gd2.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:       "/wrong.bin",
		Size:       int64(len(data)),
		SHA256:     testSHA256(data),
		Checkpoint: badCP,
	})
	if err != nil || !res2.Verified || res2.Resumed {
		t.Fatalf("res2 = %+v, err = %v", res2, err)
	}
	if fake2.missingSessionPuts != 0 {
		t.Fatalf("stale checkpoint was probed: %d", fake2.missingSessionPuts)
	}
	if len(fake2.initMethods) != 1 {
		t.Fatalf("init count = %d, want 1", len(fake2.initMethods))
	}
}

func TestGoogleResumableAmbiguousChunkRecovery(t *testing.T) {
	withGoogleUploadChunkSize(t, 8)
	fake := newFakeGoogleUpload(t)
	fake.nextFileID = "file-ambig"
	fake.failChunkAt = 8 // chunk 2 is stored server-side, then returns 503
	gd, _ := newGoogleTestProviderAt(t, fake.handler())
	data := []byte("ambiguous-recovery!!")

	res, err := gd.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:   "/ambig.bin",
		Size:   int64(len(data)),
		SHA256: testSHA256(data),
	})
	if err != nil {
		t.Fatalf("ResumableUpload: %v", err)
	}
	if !res.Verified {
		t.Fatalf("result not verified: %+v", res)
	}
	s := fake.sessions["s1"]
	wantChunks := []string{"bytes 0-7/20", "bytes 8-15/20", "bytes 16-19/20"}
	if fmt.Sprint(s.chunks) != fmt.Sprint(wantChunks) {
		t.Fatalf("chunks = %v, want %v (no duplicate resend of chunk 2)", s.chunks, wantChunks)
	}
	if s.statusQueries != 1 {
		t.Fatalf("status queries = %d, want 1", s.statusQueries)
	}
	if !bytes.Equal(s.data, data) {
		t.Fatalf("server data = %q, want %q", s.data, data)
	}
}

func TestGoogleResumableIntegrityFailure(t *testing.T) {
	data := []byte("hello")
	ctx := context.Background()

	t.Run("new upload md5 mismatch", func(t *testing.T) {
		fake := newFakeGoogleUpload(t)
		fake.nextFileID = "file-bad-md5"
		fake.completeMD5Override = strings.Repeat("0", 32)
		gd, _ := newGoogleTestProviderAt(t, fake.handler())
		res, err := gd.ResumableUpload(ctx, bytes.NewReader(data), providers.ResumableUploadOptions{
			Path: "/bad.txt", Size: int64(len(data)), SHA256: testSHA256(data),
		})
		if res != nil || !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("res=%+v err=%v, want ErrIntegrity", res, err)
		}
		if len(fake.deletedIDs) != 1 || fake.deletedIDs[0] != "file-bad-md5" {
			t.Fatalf("corrupt new file not cleaned up: deleted=%v", fake.deletedIDs)
		}
	})

	t.Run("new upload size mismatch", func(t *testing.T) {
		fake := newFakeGoogleUpload(t)
		fake.nextFileID = "file-bad-size"
		badSize := int64(4)
		fake.completeSizeOverride = &badSize
		gd, _ := newGoogleTestProviderAt(t, fake.handler())
		res, err := gd.ResumableUpload(ctx, bytes.NewReader(data), providers.ResumableUploadOptions{
			Path: "/bad-size.txt", Size: int64(len(data)), SHA256: testSHA256(data),
		})
		if res != nil || !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("res=%+v err=%v, want ErrIntegrity", res, err)
		}
		if len(fake.deletedIDs) != 1 || fake.deletedIDs[0] != "file-bad-size" {
			t.Fatalf("corrupt new file not cleaned up: deleted=%v", fake.deletedIDs)
		}
	})

	t.Run("update md5 mismatch preserves file", func(t *testing.T) {
		fake := newFakeGoogleUpload(t)
		fake.seed("file-upd", "existing.txt", "text/plain", []byte("old!!"), "root")
		fake.completeMD5Override = strings.Repeat("f", 32)
		gd, _ := newGoogleTestProviderAt(t, fake.handler())
		res, err := gd.ResumableUpload(ctx, bytes.NewReader(data), providers.ResumableUploadOptions{
			Path: "/existing.txt", Size: int64(len(data)), Overwrite: true, SHA256: testSHA256(data),
		})
		if res != nil || !errors.Is(err, model.ErrIntegrity) {
			t.Fatalf("res=%+v err=%v, want ErrIntegrity", res, err)
		}
		if len(fake.deletedIDs) != 0 {
			t.Fatalf("in-place update file was deleted: %v", fake.deletedIDs)
		}
		if _, ok := fake.files["file-upd"]; !ok {
			t.Fatalf("existing file metadata missing after failed update")
		}
	})
}

func TestGoogleRemoteChecksum(t *testing.T) {
	fake := newFakeGoogleUpload(t)
	fake.seed("f1", "plain.txt", "text/plain", []byte("hello world"), "root")
	fake.files["f1"]["etag"] = "etag-json"
	fake.files["f1"]["md5Checksum"] = "abc123"
	fake.files["f2"] = map[string]any{
		"id": "f2", "name": "Doc", "mimeType": "application/vnd.google-apps.document",
		"etag": "etag-doc", "modifiedTime": "2026-01-02T03:04:05Z", "parents": []string{"root"},
	}
	fake.files["f3"] = map[string]any{
		"id": "f3", "name": "no-md5.bin", "mimeType": "application/octet-stream",
		"size": "7", "etag": "etag-3", "modifiedTime": "2026-01-02T03:04:05Z", "parents": []string{"root"},
	}
	fake.files["f4"] = map[string]any{
		"id": "f4", "name": "no-etag.bin", "mimeType": "application/octet-stream",
		"size": "3", "modifiedTime": "2026-01-02T03:04:05Z", "parents": []string{"root"},
	}
	gd, _ := newGoogleTestProviderAt(t, fake.handler())
	ctx := context.Background()

	cs, err := gd.RemoteChecksum(ctx, "/plain.txt")
	if err != nil {
		t.Fatalf("RemoteChecksum plain: %v", err)
	}
	if cs.Size != 11 || cs.MD5 != "abc123" || cs.ETag != "abc123" {
		t.Fatalf("plain checksum = %+v", cs)
	}

	cs, err = gd.RemoteChecksum(ctx, "/Doc")
	if err != nil {
		t.Fatalf("RemoteChecksum native: %v", err)
	}
	if cs.Size != 0 || cs.MD5 != "" || cs.ETag != "etag-doc" {
		t.Fatalf("native checksum = %+v", cs)
	}

	cs, err = gd.RemoteChecksum(ctx, "/no-md5.bin")
	if err != nil {
		t.Fatalf("RemoteChecksum no-md5: %v", err)
	}
	if cs.Size != 7 || cs.MD5 != "" || cs.ETag != "etag-3" {
		t.Fatalf("no-md5 checksum = %+v", cs)
	}

	cs, err = gd.RemoteChecksum(ctx, "/no-etag.bin")
	if err != nil {
		t.Fatalf("RemoteChecksum no-etag: %v", err)
	}
	if cs.Size != 3 || cs.MD5 != "" || cs.ETag != "f4:2026-01-02T03:04:05Z" {
		t.Fatalf("no-etag checksum = %+v", cs)
	}

	fieldsSeen := false
	for _, f := range fake.metaFields {
		if strings.Contains(f, "md5Checksum") && strings.Contains(f, "etag") {
			fieldsSeen = true
		}
	}
	if !fieldsSeen {
		t.Fatalf("metadata fields = %v, want md5Checksum and etag", fake.metaFields)
	}
}

func TestGoogleResumableZeroByteUpload(t *testing.T) {
	fake := newFakeGoogleUpload(t)
	fake.nextFileID = "file-zero"
	gd, _ := newGoogleTestProviderAt(t, fake.handler())
	data := []byte{}
	res, err := gd.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path: "/zero.txt", Size: 0, SHA256: testSHA256(data),
	})
	if err != nil {
		t.Fatalf("ResumableUpload zero: %v", err)
	}
	if res == nil || !res.Verified || res.Verification != "size+md5" {
		t.Fatalf("result = %+v", res)
	}
	if res.Checksum.Size != 0 || res.Checksum.MD5 != testMD5Hex(nil) || res.File.Path != "/zero.txt" {
		t.Fatalf("result checksum/file = %+v %+v", res.Checksum, res.File)
	}
	if len(fake.initHeaders) != 1 || fake.initHeaders[0].Get("X-Upload-Content-Length") != "0" {
		t.Fatalf("init headers = %v", fake.initHeaders)
	}
	s := fake.sessions["s1"]
	if s == nil || !s.completed || s.zeroUploads != 1 || fmt.Sprint(s.chunks) != fmt.Sprint([]string{"bytes */0"}) {
		t.Fatalf("zero session = %+v", s)
	}
}
