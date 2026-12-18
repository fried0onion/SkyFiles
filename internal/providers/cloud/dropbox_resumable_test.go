package cloud

import (
	"bytes"
	"context"
	"crypto/sha256"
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

func dbxTestWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// dbxTestContentHash is an independent implementation of the Dropbox
// content_hash algorithm used by tests.
func dbxTestContentHash(data []byte) string {
	outer := sha256.New()
	for off := 0; off < len(data); {
		end := off + 4*1024*1024
		if end > len(data) {
			end = len(data)
		}
		sum := sha256.Sum256(data[off:end])
		_, _ = outer.Write(sum[:])
		off = end
	}
	return hex.EncodeToString(outer.Sum(nil))
}

func dbxTestSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type fakeDropboxFile struct {
	data    []byte
	isDir   bool
	id      string
	corrupt bool
}

type fakeDropboxSession struct {
	id   string
	data []byte
}

type fakeDropboxAppendRequest struct {
	SessionID string
	Offset    int64
	Body      []byte
}

type fakeDropboxFinishRequest struct {
	SessionID      string
	Offset         int64
	Body           []byte
	Path           string
	Mode           string
	StrictConflict bool
}

type fakeDropboxFailure struct {
	Offset          int64
	Status          int
	Remaining       int // -1 means fail forever
	ApplyBeforeFail bool
}

type fakeDropboxServer struct {
	files    map[string]*fakeDropboxFile
	sessions map[string]*fakeDropboxSession

	nextSession     int
	startCalls      int
	appendReqs      []fakeDropboxAppendRequest
	finishReqs      []fakeDropboxFinishRequest
	failAppend      *fakeDropboxFailure
	corruptNewFiles bool
}

func newFakeDropboxServer() *fakeDropboxServer {
	return &fakeDropboxServer{
		files:    map[string]*fakeDropboxFile{},
		sessions: map[string]*fakeDropboxSession{},
	}
}

func (f *fakeDropboxServer) meta(path string) (map[string]any, bool) {
	file, ok := f.files[model.NormalizePath(path)]
	if !ok {
		return nil, false
	}
	name := model.BaseName(path)
	if file.id == "" {
		file.id = "id:" + name
	}
	if file.isDir {
		return map[string]any{
			".tag":         "folder",
			"name":         name,
			"path_display": model.NormalizePath(path),
			"path_lower":   strings.ToLower(model.NormalizePath(path)),
			"id":           file.id,
		}, true
	}
	hash := dbxTestContentHash(file.data)
	if file.corrupt {
		hash = "corrupted-content-hash"
	}
	return map[string]any{
		".tag":            "file",
		"name":            name,
		"path_display":    model.NormalizePath(path),
		"path_lower":      strings.ToLower(model.NormalizePath(path)),
		"id":              file.id,
		"size":            len(file.data),
		"content_hash":    hash,
		"server_modified": "2026-01-02T03:04:05Z",
		"client_modified": "2026-01-02T03:04:05Z",
	}, true
}

func (f *fakeDropboxServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		const contentPrefix = "/content/2"
		switch {
		case r.URL.Path == "/2/files/get_metadata":
			var arg struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&arg)
			if m, ok := f.meta(arg.Path); ok {
				dbxTestWriteJSON(w, http.StatusOK, m)
			} else {
				dbxTestWriteJSON(w, http.StatusConflict, map[string]any{
					"error_summary": "path/not_found/...",
					"error":         map[string]any{".tag": "path"},
				})
			}
		case r.URL.Path == contentPrefix+"/files/upload_session/start":
			var arg map[string]any
			_ = json.Unmarshal([]byte(r.Header.Get("Dropbox-API-Arg")), &arg)
			_, _ = io.Copy(io.Discard, r.Body)
			f.startCalls++
			f.nextSession++
			id := fmt.Sprintf("s%d", f.nextSession)
			f.sessions[id] = &fakeDropboxSession{id: id}
			dbxTestWriteJSON(w, http.StatusOK, map[string]any{"session_id": id})
		case r.URL.Path == contentPrefix+"/files/upload_session/append_v2":
			var arg struct {
				Cursor struct {
					SessionID string `json:"session_id"`
					Offset    int64  `json:"offset"`
				} `json:"cursor"`
			}
			if err := json.Unmarshal([]byte(r.Header.Get("Dropbox-API-Arg")), &arg); err != nil {
				http.Error(w, "bad arg", http.StatusBadRequest)
				return
			}
			body, _ := io.ReadAll(r.Body)
			f.appendReqs = append(f.appendReqs, fakeDropboxAppendRequest{
				SessionID: arg.Cursor.SessionID,
				Offset:    arg.Cursor.Offset,
				Body:      append([]byte(nil), body...),
			})
			sess, ok := f.sessions[arg.Cursor.SessionID]
			if !ok {
				dbxTestWriteJSON(w, http.StatusConflict, map[string]any{
					"error_summary": "session/not_found/...",
					"error":         map[string]any{".tag": "not_found"},
				})
				return
			}
			if fail := f.failAppend; fail != nil && fail.Offset == arg.Cursor.Offset && fail.Remaining != 0 {
				if fail.Remaining > 0 {
					fail.Remaining--
				}
				if fail.ApplyBeforeFail && arg.Cursor.Offset == int64(len(sess.data)) {
					sess.data = append(sess.data, body...)
				}
				dbxTestWriteJSON(w, fail.Status, map[string]any{"error_summary": "internal_error/..."})
				return
			}
			if arg.Cursor.Offset != int64(len(sess.data)) {
				dbxTestWriteJSON(w, http.StatusConflict, map[string]any{
					"error_summary": fmt.Sprintf("incorrect_offset/%d/...", len(sess.data)),
					"error": map[string]any{
						".tag":           "incorrect_offset",
						"correct_offset": len(sess.data),
					},
				})
				return
			}
			sess.data = append(sess.data, body...)
			dbxTestWriteJSON(w, http.StatusOK, map[string]any{})
		case r.URL.Path == contentPrefix+"/files/upload_session/finish":
			var arg struct {
				Cursor struct {
					SessionID string `json:"session_id"`
					Offset    int64  `json:"offset"`
				} `json:"cursor"`
				Commit struct {
					Path           string `json:"path"`
					Mode           string `json:"mode"`
					StrictConflict bool   `json:"strict_conflict"`
				} `json:"commit"`
			}
			if err := json.Unmarshal([]byte(r.Header.Get("Dropbox-API-Arg")), &arg); err != nil {
				http.Error(w, "bad arg", http.StatusBadRequest)
				return
			}
			body, _ := io.ReadAll(r.Body)
			f.finishReqs = append(f.finishReqs, fakeDropboxFinishRequest{
				SessionID:      arg.Cursor.SessionID,
				Offset:         arg.Cursor.Offset,
				Body:           append([]byte(nil), body...),
				Path:           arg.Commit.Path,
				Mode:           arg.Commit.Mode,
				StrictConflict: arg.Commit.StrictConflict,
			})
			sess, ok := f.sessions[arg.Cursor.SessionID]
			if !ok {
				dbxTestWriteJSON(w, http.StatusConflict, map[string]any{
					"error_summary": "lookup_failed/not_found/...",
					"error":         map[string]any{".tag": "lookup_failed"},
				})
				return
			}
			if arg.Cursor.Offset != int64(len(sess.data)) {
				dbxTestWriteJSON(w, http.StatusConflict, map[string]any{
					"error_summary": fmt.Sprintf("incorrect_offset/%d/...", len(sess.data)),
					"error": map[string]any{
						".tag":           "incorrect_offset",
						"correct_offset": len(sess.data),
					},
				})
				return
			}
			path := model.NormalizePath(arg.Commit.Path)
			if arg.Commit.Mode == "add" {
				if _, exists := f.files[path]; exists {
					dbxTestWriteJSON(w, http.StatusConflict, map[string]any{
						"error_summary": "path/conflict/file/...",
						"error":         map[string]any{".tag": "path"},
					})
					return
				}
			}
			data := append(append([]byte(nil), sess.data...), body...)
			f.files[path] = &fakeDropboxFile{data: data, id: "id:" + model.BaseName(path), corrupt: f.corruptNewFiles}
			delete(f.sessions, arg.Cursor.SessionID)
			if m, ok := f.meta(path); ok {
				dbxTestWriteJSON(w, http.StatusOK, m)
			} else {
				dbxTestWriteJSON(w, http.StatusOK, map[string]any{})
			}
		default:
			http.NotFound(w, r)
		}
	})
}

func newDropboxResumableProvider(t *testing.T, fake *fakeDropboxServer) *Dropbox {
	t.Helper()
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	oldAPI, oldContent, oldTok := dropboxAPIBase, dropboxContentBase, dropboxTokenURL
	dropboxAPIBase = srv.URL + "/2"
	dropboxContentBase = srv.URL + "/content/2"
	dropboxTokenURL = srv.URL + "/token"
	t.Cleanup(func() { dropboxAPIBase, dropboxContentBase, dropboxTokenURL = oldAPI, oldContent, oldTok })
	p, err := newDropbox(testAccount("dropbox", map[string]string{"client_id": "cid"}), map[string]string{"refresh_token": "ref"})
	if err != nil {
		t.Fatal(err)
	}
	dbx := p.(*Dropbox)
	dbx.ts.accessToken = "tok"
	dbx.ts.expiry = time.Now().Add(time.Hour)
	return dbx
}

func setDropboxTestChunking(t *testing.T, chunkSize int64) {
	t.Helper()
	oldChunk, oldBackoff := dropboxUploadChunkSize, dropboxRetryBackoff
	dropboxUploadChunkSize = chunkSize
	dropboxRetryBackoff = time.Millisecond
	t.Cleanup(func() {
		dropboxUploadChunkSize = oldChunk
		dropboxRetryBackoff = oldBackoff
	})
}

func TestDropboxResumableUploadChunked(t *testing.T) {
	setDropboxTestChunking(t, 8)
	fake := newFakeDropboxServer()
	dbx := newDropboxResumableProvider(t, fake)
	data := []byte("0123456789abcdefghij") // 20 bytes: 8 + 8 + 4

	var checkpoints [][]byte
	var progress []int64
	res, err := dbx.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:      "/dir/file.bin",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    dbxTestSHA256(data),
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
	if !res.Verified || res.Verification != "size+content_hash" || res.Resumed {
		t.Fatalf("result = %+v", res)
	}
	if res.File.Name != "file.bin" || res.File.Path != "/dir/file.bin" || res.File.Size != 20 {
		t.Fatalf("file = %+v", res.File)
	}
	expectedHash := dbxTestContentHash(data)
	if res.Checksum.ContentHash != expectedHash || res.Checksum.Size != int64(len(data)) {
		t.Fatalf("checksum = %+v, want hash %s", res.Checksum, expectedHash)
	}
	stored := fake.files["/dir/file.bin"]
	if stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("stored = %+v", stored)
	}
	if fake.startCalls != 1 || len(fake.finishReqs) != 1 {
		t.Fatalf("startCalls=%d finish=%d", fake.startCalls, len(fake.finishReqs))
	}
	if len(fake.appendReqs) != 2 || fake.appendReqs[0].Offset != 0 || fake.appendReqs[1].Offset != 8 {
		t.Fatalf("append requests = %+v", fake.appendReqs)
	}
	if !bytes.Equal(fake.appendReqs[0].Body, data[:8]) || !bytes.Equal(fake.appendReqs[1].Body, data[8:16]) {
		t.Fatalf("append bodies = %q / %q", fake.appendReqs[0].Body, fake.appendReqs[1].Body)
	}
	fin := fake.finishReqs[0]
	if fin.Offset != 16 || !bytes.Equal(fin.Body, data[16:]) || fin.Path != "/dir/file.bin" || fin.Mode != "overwrite" || fin.StrictConflict {
		t.Fatalf("finish request = %+v", fin)
	}
	if len(checkpoints) != 3 {
		t.Fatalf("checkpoints = %d, want 3 (start + two appends)", len(checkpoints))
	}
	var cp dropboxUploadCheckpoint
	if err := json.Unmarshal(checkpoints[len(checkpoints)-1], &cp); err != nil {
		t.Fatal(err)
	}
	if cp.Version != 1 || cp.Path != "/dir/file.bin" || cp.Size != 20 || cp.SHA256 != dbxTestSHA256(data) || cp.SessionID != "s1" || cp.Offset != 16 {
		t.Fatalf("checkpoint = %+v", cp)
	}
	if len(progress) == 0 || progress[len(progress)-1] != 20 {
		t.Fatalf("progress = %v", progress)
	}
}

func TestDropboxResumableResumeAfterFailure(t *testing.T) {
	setDropboxTestChunking(t, 8)
	fake := newFakeDropboxServer()
	fake.failAppend = &fakeDropboxFailure{Offset: 8, Status: http.StatusInternalServerError, Remaining: -1}
	dbx := newDropboxResumableProvider(t, fake)
	data := []byte("0123456789abcdefghij")

	var checkpoints [][]byte
	opts := providers.ResumableUploadOptions{
		Path:      "/resume.bin",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    dbxTestSHA256(data),
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
	}
	_, err := dbx.ResumableUpload(context.Background(), bytes.NewReader(data), opts)
	if !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("first run err = %v, want ErrUnavailable", err)
	}
	if len(checkpoints) != 2 {
		t.Fatalf("checkpoints after failure = %d, want 2", len(checkpoints))
	}
	var cp dropboxUploadCheckpoint
	if err := json.Unmarshal(checkpoints[1], &cp); err != nil {
		t.Fatal(err)
	}
	if cp.Offset != 8 || cp.SessionID != "s1" {
		t.Fatalf("checkpoint = %+v", cp)
	}
	if got := len(fake.appendReqs); got == 0 {
		t.Fatal("no append requests recorded")
	}
	// No finish should have been attempted before the failed chunk succeeded.
	if len(fake.finishReqs) != 0 {
		t.Fatalf("finish requests after failure = %d", len(fake.finishReqs))
	}
	firstRunAppendLen := len(fake.appendReqs)

	fake.failAppend = nil
	opts.Checkpoint = checkpoints[1]
	res, err := dbx.ResumableUpload(context.Background(), bytes.NewReader(data), opts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !res.Verified || !res.Resumed {
		t.Fatalf("result = %+v", res)
	}
	if stored := fake.files["/resume.bin"]; stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("stored = %+v", stored)
	}
	if fake.startCalls != 1 {
		t.Fatalf("startCalls = %d, want 1 (resumed same session)", fake.startCalls)
	}
	resumedAppends := fake.appendReqs[firstRunAppendLen:]
	if len(resumedAppends) != 1 || resumedAppends[0].Offset != 8 || !bytes.Equal(resumedAppends[0].Body, data[8:16]) {
		t.Fatalf("resumed appends = %+v", resumedAppends)
	}
	if len(fake.finishReqs) != 1 || fake.finishReqs[0].Offset != 16 || !bytes.Equal(fake.finishReqs[0].Body, data[16:]) {
		t.Fatalf("finish requests = %+v", fake.finishReqs)
	}
}

func TestDropboxResumableIncorrectOffsetRecovery(t *testing.T) {
	setDropboxTestChunking(t, 8)
	fake := newFakeDropboxServer()
	// The server applies chunk 1 but the client sees an ambiguous 500; the
	// replayed append at offset 0 returns incorrect_offset with correct_offset 8.
	fake.failAppend = &fakeDropboxFailure{
		Offset:          0,
		Status:          http.StatusInternalServerError,
		Remaining:       1,
		ApplyBeforeFail: true,
	}
	dbx := newDropboxResumableProvider(t, fake)
	data := []byte("0123456789abcdefghij")
	var offsets []int64
	res, err := dbx.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:      "/offset.bin",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    dbxTestSHA256(data),
		OnCheckpoint: func(cp []byte) error {
			var c dropboxUploadCheckpoint
			if err := json.Unmarshal(cp, &c); err != nil {
				return err
			}
			offsets = append(offsets, c.Offset)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("ResumableUpload: %v", err)
	}
	if !res.Verified {
		t.Fatalf("result = %+v", res)
	}
	stored := fake.files["/offset.bin"]
	if stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("stored = %q (want %q)", stored.data, data)
	}
	// start cp(0), recovery cp(8), chunk2 cp(16)
	if fmt.Sprint(offsets) != "[0 8 16]" {
		t.Fatalf("checkpoint offsets = %v, want [0 8 16]", offsets)
	}
	if len(fake.appendReqs) != 3 || fake.appendReqs[0].Offset != 0 || fake.appendReqs[1].Offset != 0 || fake.appendReqs[2].Offset != 8 {
		t.Fatalf("append offsets = %+v", fake.appendReqs)
	}
	if len(fake.finishReqs) != 1 || fake.finishReqs[0].Offset != 16 {
		t.Fatalf("finish = %+v", fake.finishReqs)
	}
}

func TestDropboxResumableExpiredSessionStartsFresh(t *testing.T) {
	setDropboxTestChunking(t, 8)
	fake := newFakeDropboxServer()
	fake.failAppend = &fakeDropboxFailure{Offset: 8, Status: http.StatusInternalServerError, Remaining: -1}
	dbx := newDropboxResumableProvider(t, fake)
	data := []byte("0123456789abcdefghij")
	var checkpoints [][]byte
	opts := providers.ResumableUploadOptions{
		Path:      "/expired.bin",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    dbxTestSHA256(data),
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
	}
	if _, err := dbx.ResumableUpload(context.Background(), bytes.NewReader(data), opts); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("first run err = %v, want ErrUnavailable", err)
	}
	// Expire the server-side session.
	for id := range fake.sessions {
		delete(fake.sessions, id)
	}
	fake.failAppend = nil
	opts.Checkpoint = checkpoints[len(checkpoints)-1]
	res, err := dbx.ResumableUpload(context.Background(), bytes.NewReader(data), opts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !res.Verified || res.Resumed {
		t.Fatalf("result = %+v (want fresh session, Resumed=false)", res)
	}
	if fake.startCalls != 2 {
		t.Fatalf("startCalls = %d, want 2", fake.startCalls)
	}
	if stored := fake.files["/expired.bin"]; stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("stored = %+v", stored)
	}
}

func TestDropboxResumableOverwriteFalse(t *testing.T) {
	setDropboxTestChunking(t, 8)
	fake := newFakeDropboxServer()
	fake.files["/exists.txt"] = &fakeDropboxFile{data: []byte("old")}
	fake.files["/dir"] = &fakeDropboxFile{isDir: true}
	dbx := newDropboxResumableProvider(t, fake)

	_, err := dbx.ResumableUpload(context.Background(), bytes.NewReader([]byte("new")), providers.ResumableUploadOptions{
		Path:      "/exists.txt",
		Size:      3,
		Overwrite: false,
	})
	if !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("overwrite=false err = %v, want ErrAlreadyExists", err)
	}
	if fake.startCalls != 0 {
		t.Fatalf("startCalls = %d, want 0", fake.startCalls)
	}
	if string(fake.files["/exists.txt"].data) != "old" {
		t.Fatalf("existing file was modified")
	}
	_, err = dbx.ResumableUpload(context.Background(), bytes.NewReader([]byte("new")), providers.ResumableUploadOptions{
		Path:      "/dir",
		Size:      3,
		Overwrite: true,
	})
	if !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("directory target err = %v, want ErrAlreadyExists", err)
	}
}

func TestDropboxResumableIntegrityMismatch(t *testing.T) {
	setDropboxTestChunking(t, 8)
	fake := newFakeDropboxServer()
	fake.corruptNewFiles = true
	dbx := newDropboxResumableProvider(t, fake)
	data := []byte("verify me")

	res, err := dbx.ResumableUpload(context.Background(), bytes.NewReader(data), providers.ResumableUploadOptions{
		Path:      "/bad.bin",
		Size:      int64(len(data)),
		Overwrite: true,
		SHA256:    dbxTestSHA256(data),
	})
	if !errors.Is(err, model.ErrIntegrity) {
		t.Fatalf("err = %v, want ErrIntegrity", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil", res)
	}
	// The just-committed file is kept for inspection.
	if stored := fake.files["/bad.bin"]; stored == nil || !bytes.Equal(stored.data, data) {
		t.Fatalf("stored = %+v", stored)
	}
}

func TestDropboxResumableZeroByte(t *testing.T) {
	setDropboxTestChunking(t, 8)
	fake := newFakeDropboxServer()
	dbx := newDropboxResumableProvider(t, fake)
	var checkpoints [][]byte
	res, err := dbx.ResumableUpload(context.Background(), bytes.NewReader(nil), providers.ResumableUploadOptions{
		Path:      "/empty.bin",
		Size:      0,
		Overwrite: true,
		SHA256:    dbxTestSHA256(nil),
		OnCheckpoint: func(cp []byte) error {
			checkpoints = append(checkpoints, append([]byte(nil), cp...))
			return nil
		},
	})
	if err != nil {
		t.Fatalf("ResumableUpload: %v", err)
	}
	if !res.Verified || res.Verification != "size+content_hash" {
		t.Fatalf("result = %+v", res)
	}
	if res.Checksum.ContentHash != dbxTestContentHash(nil) || res.Checksum.Size != 0 {
		t.Fatalf("checksum = %+v", res.Checksum)
	}
	if fake.startCalls != 1 || len(fake.appendReqs) != 0 || len(fake.finishReqs) != 1 {
		t.Fatalf("start=%d append=%d finish=%d", fake.startCalls, len(fake.appendReqs), len(fake.finishReqs))
	}
	fin := fake.finishReqs[0]
	if fin.Offset != 0 || len(fin.Body) != 0 {
		t.Fatalf("finish = %+v", fin)
	}
	if stored := fake.files["/empty.bin"]; stored == nil || len(stored.data) != 0 {
		t.Fatalf("stored = %+v", stored)
	}
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoints = %d, want 1", len(checkpoints))
	}
}

func TestDropboxRemoteChecksum(t *testing.T) {
	fake := newFakeDropboxServer()
	data := []byte("hello world")
	fake.files["/a.txt"] = &fakeDropboxFile{data: data, id: "id:file1"}
	fake.files["/folder"] = &fakeDropboxFile{isDir: true, id: "id:dir"}
	dbx := newDropboxResumableProvider(t, fake)

	rc, err := dbx.RemoteChecksum(context.Background(), "/a.txt")
	if err != nil {
		t.Fatalf("RemoteChecksum: %v", err)
	}
	wantHash := dbxTestContentHash(data)
	if rc.Size != int64(len(data)) || rc.ContentHash != wantHash || rc.ETag != "id:file1/"+wantHash {
		t.Fatalf("checksum = %+v", rc)
	}
	if _, err := dbx.RemoteChecksum(context.Background(), "/missing.txt"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("missing err = %v, want ErrNotFound", err)
	}
	if _, err := dbx.RemoteChecksum(context.Background(), "/folder"); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("folder err = %v, want ErrNotFile", err)
	}
}
