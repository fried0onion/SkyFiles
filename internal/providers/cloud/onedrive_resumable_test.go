package cloud

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

func odTestWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func odTestSHA1(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func odTestSHA256(data []byte) string {
	return dbxTestSHA256(data)
}

func odTestError(w http.ResponseWriter, status int, code, msg string) {
	odTestWriteJSON(w, status, map[string]any{
		"error": map[string]any{"code": code, "message": msg},
	})
}

func odTestParseContentRange(h string) (start, end, total int64, err error) {
	if !strings.HasPrefix(h, "bytes ") {
		return 0, 0, 0, fmt.Errorf("bad content-range %q", h)
	}
	rest := strings.TrimPrefix(h, "bytes ")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return 0, 0, 0, fmt.Errorf("bad content-range %q", h)
	}
	bounds := strings.Split(parts[0], "-")
	if len(bounds) != 2 {
		return 0, 0, 0, fmt.Errorf("bad content-range %q", h)
	}
	if start, err = odTestParseInt64(bounds[0]); err != nil {
		return 0, 0, 0, err
	}
	if end, err = odTestParseInt64(bounds[1]); err != nil {
		return 0, 0, 0, err
	}
	if total, err = odTestParseInt64(parts[1]); err != nil {
		return 0, 0, 0, err
	}
	return start, end, total, nil
}

func odTestParseInt64(s string) (int64, error) {
	var n int64
	if s == "" {
		return 0, fmt.Errorf("empty number")
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("bad number %q", s)
		}
		n = n*10 + int64(c-'0')
	}
	return n, nil
}

type fakeOneDriveFile struct {
	data  []byte
	isDir bool
}

type fakeOneDriveSession struct {
	id        string
	remote    string
	data      []byte
	total     int64
	completed bool
}

type fakeOneDrivePutRequest struct {
	SessionID string
	RangeHdr  string
	Start     int64
	End       int64
	Total     int64
	Body      []byte
	Auth      string
}

type fakeOneDriveFailure struct {
	Start     int64
	Status    int
	Remaining int // -1 means fail forever
}

type fakeOneDriveServer struct {
	baseURL  string
	files    map[string]*fakeOneDriveFile
	sessions map[string]*fakeOneDriveSession

	sha1Overrides map[string]string
	sizeOverrides map[string]int64

	nextSession   int
	createCalls   int
	createBody    []map[string]any
	putReqs       []fakeOneDrivePutRequest
	failPut       *fakeOneDriveFailure
	sawUploadAuth bool
}

func newFakeOneDriveServer() *fakeOneDriveServer {
	return &fakeOneDriveServer{
		files:         map[string]*fakeOneDriveFile{},
		sessions:      map[string]*fakeOneDriveSession{},
		sha1Overrides: map[string]string{},
		sizeOverrides: map[string]int64{},
	}
}

func (f *fakeOneDriveServer) itemJSON(remote string) (map[string]any, bool) {
	remote = model.NormalizePath(remote)
	file, ok := f.files[remote]
	if !ok {
		return nil, false
	}
	name := model.BaseName(remote)
	id := "id-" + name
	if file.isDir {
		return map[string]any{
			"id":                   id,
			"name":                 name,
			"size":                 0,
			"lastModifiedDateTime": "2026-01-02T03:04:05Z",
			"createdDateTime":      "2026-01-02T03:04:05Z",
			"eTag":                 "etag-" + name,
			"cTag":                 "ctag-" + name,
			"folder":               map[string]any{"childCount": 0},
		}, true
	}
	sha := strings.ToUpper(odTestSHA1(file.data))
	if ov, ok := f.sha1Overrides[remote]; ok {
		sha = ov
	}
	size := int64(len(file.data))
	if ov, ok := f.sizeOverrides[remote]; ok {
		size = ov
	}
	return map[string]any{
		"id":                   id,
		"name":                 name,
		"size":                 size,
		"lastModifiedDateTime": "2026-01-02T03:04:05Z",
		"createdDateTime":      "2026-01-02T03:04:05Z",
		"eTag":                 "etag-" + name,
		"cTag":                 "ctag-" + name,
		"file": map[string]any{
			"mimeType": "application/octet-stream",
			"hashes":   map[string]any{"sha1Hash": sha},
		},
		"parentReference": map[string]any{
			"path": "/drive/root:" + model.ParentPath(remote),
		},
	}, true
}

func (f *fakeOneDriveServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/upload/") {
			f.handleUpload(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		const rootPrefix = "/me/drive/root:"
		p := strings.TrimPrefix(r.URL.Path, "/v1.0")
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(p, rootPrefix) && !strings.Contains(p, ":/content"):
			remote := strings.TrimPrefix(p, rootPrefix)
			remote = strings.TrimSuffix(remote, ":")
			remote = model.NormalizePath(remote)
			if item, ok := f.itemJSON(remote); ok {
				odTestWriteJSON(w, http.StatusOK, item)
			} else {
				odTestError(w, http.StatusNotFound, "itemNotFound", "item not found")
			}
		case r.Method == http.MethodPost && strings.HasSuffix(p, ":/createUploadSession"):
			remote := strings.TrimPrefix(p, rootPrefix)
			remote = strings.TrimSuffix(remote, ":/createUploadSession")
			remote = model.NormalizePath(remote)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.createCalls++
			f.createBody = append(f.createBody, body)
			behavior := ""
			if item, ok := body["item"].(map[string]any); ok {
				behavior, _ = item["@microsoft.graph.conflictBehavior"].(string)
			}
			if behavior == "fail" {
				if _, exists := f.files[remote]; exists {
					odTestError(w, http.StatusConflict, "nameAlreadyExists", "already exists")
					return
				}
			}
			f.nextSession++
			id := fmt.Sprintf("s%d", f.nextSession)
			f.sessions[id] = &fakeOneDriveSession{id: id, remote: remote}
			odTestWriteJSON(w, http.StatusOK, map[string]any{
				"uploadUrl":          f.baseURL + "/upload/" + id,
				"expirationDateTime": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				"nextExpectedRanges": []string{"0-"},
			})
		default:
			http.NotFound(w, r)
		}
	})
}

func (f *fakeOneDriveServer) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		f.sawUploadAuth = true
		http.Error(w, "upload url must not receive Authorization", http.StatusBadRequest)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/upload/")
	switch r.Method {
	case http.MethodGet:
		sess, ok := f.sessions[id]
		if !ok {
			odTestError(w, http.StatusGone, "itemNotFound", "upload session expired")
			return
		}
		ranges := []string{}
		if !sess.completed {
			ranges = []string{fmt.Sprintf("%d-", len(sess.data))}
		}
		odTestWriteJSON(w, http.StatusOK, map[string]any{
			"expirationDateTime": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			"nextExpectedRanges": ranges,
		})
	case http.MethodPut:
		start, end, total, err := odTestParseContentRange(r.Header.Get("Content-Range"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.putReqs = append(f.putReqs, fakeOneDrivePutRequest{
			SessionID: id,
			RangeHdr:  r.Header.Get("Content-Range"),
			Start:     start,
			End:       end,
			Total:     total,
			Body:      append([]byte(nil), body...),
			Auth:      r.Header.Get("Authorization"),
		})
		sess, ok := f.sessions[id]
		if !ok {
			odTestError(w, http.StatusGone, "itemNotFound", "upload session expired")
			return
		}
		if fail := f.failPut; fail != nil && fail.Start == start && fail.Remaining != 0 {
			if fail.Remaining > 0 {
				fail.Remaining--
			}
			odTestError(w, fail.Status, "generalException", "temporary failure")
			return
		}
		if sess.completed {
			odTestError(w, http.StatusNotFound, "itemNotFound", "session already completed")
			return
		}
		if start != int64(len(sess.data)) {
			odTestError(w, http.StatusRequestedRangeNotSatisfiable, "invalidRange", "range does not match session offset")
			return
		}
		sess.data = append(sess.data, body...)
		sess.total = total
		if total == 0 || int64(len(sess.data)) >= total {
			sess.completed = true
			data := append([]byte(nil), sess.data...)
			f.files[sess.remote] = &fakeOneDriveFile{data: data}
			item, _ := f.itemJSON(sess.remote)
			odTestWriteJSON(w, http.StatusOK, item)
			return
		}
		odTestWriteJSON(w, http.StatusAccepted, map[string]any{
			"expirationDateTime": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			"nextExpectedRanges": []string{fmt.Sprintf("%d-", len(sess.data))},
		})
	default:
		http.NotFound(w, r)
	}
}

func newOneDriveResumableProvider(t *testing.T, fake *fakeOneDriveServer) *OneDrive {
	t.Helper()
	srv := httptest.NewServer(fake.handler())
	fake.baseURL = srv.URL
	t.Cleanup(srv.Close)
	oldGraph := graphBase
	graphBase = srv.URL + "/v1.0"
	t.Cleanup(func() { graphBase = oldGraph })
	p, err := newOneDrive(testAccount("onedrive", map[string]string{"client_id": "cid"}), map[string]string{"refresh_token": "ref"})
	if err != nil {
		t.Fatal(err)
	}
	od := p.(*OneDrive)
	od.ts.accessToken = "tok"
	od.ts.expiry = time.Now().Add(time.Hour)
	return od
}

func setOneDriveTestChunking(t *testing.T, chunkSize int64) {
	t.Helper()
	oldChunk, oldBackoff := onedriveUploadChunkSize, onedriveRetryBackoff
	onedriveUploadChunkSize = chunkSize
	onedriveRetryBackoff = time.Millisecond
	t.Cleanup(func() {
		onedriveUploadChunkSize = oldChunk
		onedriveRetryBackoff = oldBackoff
	})
}

func TestOneDriveResumableUploadChunked(t *testing.T) {
	setOneDriveTestChunking(t, 8)
	fake := newFakeOneDriveServer()
	od := newOneDriveResumableProvider(t, fake)
	data := []byte("0123456789abcdefghij") // 20 bytes: 8 + 8 + 4
	wantSHA1 := odTestSHA1(data)

	var checkpoints [][]byte
	var progress []int64
	res, err := od.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:      "/dir/file.bin",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    odTestSHA256(data),
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
		OnProgress: func(done int64) {
			progress = append(progress, done)
		},
	})
	if err != nil {
		t.Fatalf("ResumableUpload: %v", err)
	}
	if !res.Verified || res.Verification != "size+sha1" || res.Resumed {
		t.Fatalf("result = %+v", res)
	}
	if res.File.Name != "file.bin" || res.File.Path != "/dir/file.bin" || res.File.Size != 20 {
		t.Fatalf("file = %+v", res.File)
	}
	if res.Checksum.SHA1 != wantSHA1 || res.Checksum.Size != int64(len(data)) {
		t.Fatalf("checksum = %+v, want sha1 %s", res.Checksum, wantSHA1)
	}
	if fake.sawUploadAuth {
		t.Fatal("uploadUrl request was sent with an Authorization header")
	}
	if stored := fake.files["/dir/file.bin"]; stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("stored = %+v", stored)
	}
	if fake.createCalls != 1 {
		t.Fatalf("createCalls = %d, want 1", fake.createCalls)
	}
	if len(fake.putReqs) != 3 {
		t.Fatalf("put requests = %d, want 3", len(fake.putReqs))
	}
	wantRanges := []string{"bytes 0-7/20", "bytes 8-15/20", "bytes 16-19/20"}
	for i, req := range fake.putReqs {
		if req.RangeHdr != wantRanges[i] || req.Auth != "" {
			t.Fatalf("put[%d] = %+v, want range %q and no auth", i, req, wantRanges[i])
		}
	}
	if !bytes.Equal(fake.putReqs[0].Body, data[:8]) || !bytes.Equal(fake.putReqs[1].Body, data[8:16]) || !bytes.Equal(fake.putReqs[2].Body, data[16:]) {
		t.Fatalf("put bodies did not match source chunks")
	}
	if len(checkpoints) != 3 {
		t.Fatalf("checkpoints = %d, want 3 (session + two 202 chunks)", len(checkpoints))
	}
	var cp onedriveUploadCheckpoint
	if err := json.Unmarshal(checkpoints[0], &cp); err != nil {
		t.Fatal(err)
	}
	if cp.Version != 1 || cp.Path != "/dir/file.bin" || cp.Size != 20 || cp.SHA256 != odTestSHA256(data) || cp.UploadURL == "" {
		t.Fatalf("checkpoint = %+v", cp)
	}
	if len(progress) == 0 || progress[len(progress)-1] != 20 {
		t.Fatalf("progress = %v", progress)
	}
}

func TestOneDriveResumableResumeQuery(t *testing.T) {
	setOneDriveTestChunking(t, 8)
	fake := newFakeOneDriveServer()
	fake.failPut = &fakeOneDriveFailure{Start: 8, Status: http.StatusInternalServerError, Remaining: -1}
	od := newOneDriveResumableProvider(t, fake)
	data := []byte("0123456789abcdefghij")

	var checkpoints [][]byte
	opts := providers.ResumableUploadOptions{
		Path:      "/resume.bin",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    odTestSHA256(data),
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
	}
	_, err := od.ResumableUpload(context.Background(), bytes.NewReader(data), opts)
	if !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("first run err = %v, want ErrUnavailable", err)
	}
	if len(checkpoints) != 2 {
		t.Fatalf("checkpoints after failure = %d, want 2", len(checkpoints))
	}
	var cp onedriveUploadCheckpoint
	if err := json.Unmarshal(checkpoints[1], &cp); err != nil {
		t.Fatal(err)
	}
	if cp.UploadURL == "" {
		t.Fatalf("checkpoint missing upload url: %+v", cp)
	}
	firstRunPuts := len(fake.putReqs)
	if fake.sessions["s1"] == nil || len(fake.sessions["s1"].data) != 8 {
		t.Fatalf("session data after failure = %+v", fake.sessions["s1"])
	}

	fake.failPut = nil
	opts.Checkpoint = checkpoints[1]
	res, err := od.ResumableUpload(context.Background(), bytes.NewReader(data), opts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !res.Verified || !res.Resumed {
		t.Fatalf("result = %+v", res)
	}
	if fake.createCalls != 1 {
		t.Fatalf("createCalls = %d, want 1 (resumed existing session)", fake.createCalls)
	}
	if stored := fake.files["/resume.bin"]; stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("stored = %+v", stored)
	}
	resumedPuts := fake.putReqs[firstRunPuts:]
	if len(resumedPuts) == 0 || resumedPuts[0].Start != 8 {
		t.Fatalf("resumed puts = %+v, want first start=8", resumedPuts)
	}
	for _, req := range resumedPuts {
		if req.Start == 0 {
			t.Fatalf("resumed upload re-sent chunk at offset 0: %+v", resumedPuts)
		}
		if req.Auth != "" {
			t.Fatalf("resumed put sent Authorization: %+v", req)
		}
	}
}

func TestOneDriveResumableExpiredSessionStartsFresh(t *testing.T) {
	setOneDriveTestChunking(t, 8)
	fake := newFakeOneDriveServer()
	fake.failPut = &fakeOneDriveFailure{Start: 8, Status: http.StatusInternalServerError, Remaining: -1}
	od := newOneDriveResumableProvider(t, fake)
	data := []byte("0123456789abcdefghij")
	var checkpoints [][]byte
	opts := providers.ResumableUploadOptions{
		Path:      "/expired.bin",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    odTestSHA256(data),
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
	}
	if _, err := od.ResumableUpload(context.Background(), bytes.NewReader(data), opts); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("first run err = %v, want ErrUnavailable", err)
	}
	// Expire the session: status query and chunk PUTs now return 410.
	for id := range fake.sessions {
		delete(fake.sessions, id)
	}
	fake.failPut = nil
	opts.Checkpoint = checkpoints[len(checkpoints)-1]
	res, err := od.ResumableUpload(context.Background(), bytes.NewReader(data), opts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !res.Verified || res.Resumed {
		t.Fatalf("result = %+v (want fresh session, Resumed=false)", res)
	}
	if fake.createCalls != 2 {
		t.Fatalf("createCalls = %d, want 2", fake.createCalls)
	}
	if stored := fake.files["/expired.bin"]; stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("stored = %+v", stored)
	}
	// The second session must have started from offset 0 and used a new URL.
	if fake.sessions["s2"] == nil || len(fake.sessions["s2"].data) != 20 {
		t.Fatalf("sessions = %+v", fake.sessions)
	}
}

func TestOneDriveResumableIntegrityMismatch(t *testing.T) {
	setOneDriveTestChunking(t, 8)
	fake := newFakeOneDriveServer()
	fake.sha1Overrides["/bad.txt"] = "0000000000000000000000000000000000000000"
	od := newOneDriveResumableProvider(t, fake)
	data := []byte("verify me")
	res, err := od.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:      "/bad.txt",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    odTestSHA256(data),
	})
	if !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("wrong sha1 err = %v, want ErrIntegrity", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil", res)
	}
	if stored := fake.files["/bad.txt"]; stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("committed file should be kept for inspection, got %+v", stored)
	}
}

func TestOneDriveResumableSizeMismatch(t *testing.T) {
	setOneDriveTestChunking(t, 8)
	fake := newFakeOneDriveServer()
	fake.sizeOverrides["/size.txt"] = 99
	od := newOneDriveResumableProvider(t, fake)
	data := []byte("verify me")
	res, err := od.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:      "/size.txt",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    odTestSHA256(data),
	})
	if !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("size mismatch err = %v, want ErrIntegrity", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil", res)
	}
}

func TestOneDriveResumableOverwriteFalse(t *testing.T) {
	setOneDriveTestChunking(t, 8)
	fake := newFakeOneDriveServer()
	fake.files["/exists.txt"] = &fakeOneDriveFile{data: []byte("old")}
	fake.files["/dir"] = &fakeOneDriveFile{isDir: true}
	od := newOneDriveResumableProvider(t, fake)

	_, err := od.ResumableUpload(context.Background(), bytes.NewReader([]byte("new")), providers.ResumableUploadOptions{
		Path:      "/exists.txt",
		Size:      3,
		Overwrite: false,
	})
	if !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("overwrite=false err = %v, want ErrAlreadyExists", err)
	}
	if fake.createCalls != 0 {
		t.Fatalf("createCalls = %d, want 0", fake.createCalls)
	}
	if string(fake.files["/exists.txt"].data) != "old" {
		t.Fatal("existing file was modified")
	}
	_, err = od.ResumableUpload(context.Background(), bytes.NewReader([]byte("new")), providers.ResumableUploadOptions{
		Path:      "/dir",
		Size:      3,
		Overwrite: true,
	})
	if !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("directory target err = %v, want ErrAlreadyExists", err)
	}
}

func TestOneDriveResumableZeroByte(t *testing.T) {
	setOneDriveTestChunking(t, 8)
	fake := newFakeOneDriveServer()
	od := newOneDriveResumableProvider(t, fake)
	var checkpoints [][]byte
	res, err := od.ResumableUpload(context.Background(), bytes.NewReader(nil), providers.ResumableUploadOptions{
		Path:      "/empty.txt",
		Size:      0,
		Overwrite: true,
		SHA256:    odTestSHA256(nil),
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
	})
	if err != nil {
		t.Fatalf("ResumableUpload: %v", err)
	}
	if !res.Verified || res.Verification != "size+sha1" {
		t.Fatalf("result = %+v", res)
	}
	if res.Checksum.SHA1 != odTestSHA1(nil) || res.Checksum.Size != 0 {
		t.Fatalf("checksum = %+v", res.Checksum)
	}
	if len(fake.putReqs) != 1 {
		t.Fatalf("put requests = %d, want 1", len(fake.putReqs))
	}
	put := fake.putReqs[0]
	if put.Total != 0 || put.Start != 0 || put.End != 0 || len(put.Body) != 0 || put.RangeHdr != "bytes 0-0/0" {
		t.Fatalf("zero-byte put = %+v", put)
	}
	if stored := fake.files["/empty.txt"]; stored == nil || len(stored.data) != 0 {
		t.Fatalf("stored = %+v", stored)
	}
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoints = %d, want 1 (session creation only)", len(checkpoints))
	}
}

func TestOneDriveRemoteChecksum(t *testing.T) {
	fake := newFakeOneDriveServer()
	data := []byte("hello world")
	fake.files["/a.txt"] = &fakeOneDriveFile{data: data}
	fake.files["/folder"] = &fakeOneDriveFile{isDir: true}
	od := newOneDriveResumableProvider(t, fake)

	rc, err := od.RemoteChecksum(context.Background(), "/a.txt")
	if err != nil {
		t.Fatalf("RemoteChecksum: %v", err)
	}
	if rc.Size != int64(len(data)) || rc.SHA1 != odTestSHA1(data) || rc.ETag != "etag-a.txt" {
		t.Fatalf("checksum = %+v", rc)
	}
	if _, err := od.RemoteChecksum(context.Background(), "/missing.txt"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("missing err = %v, want ErrNotFound", err)
	}
	if _, err := od.RemoteChecksum(context.Background(), "/folder"); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("folder err = %v, want ErrNotFile", err)
	}
}
