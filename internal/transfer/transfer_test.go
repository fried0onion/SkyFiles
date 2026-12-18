package transfer

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

// ---------------------------------------------------------------- test helpers

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func newTestClock() *testClock {
	return &testClock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestManager(t *testing.T) (*Manager, paths.Layout, *testClock) {
	t.Helper()
	root := t.TempDir()
	layout := paths.New(root)
	m, err := NewManager(layout)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	clock := newTestClock()
	m.clock = clock.Now
	m.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	return m, layout, clock
}

func newManagerWithLayout(t *testing.T, layout paths.Layout, clock *testClock) *Manager {
	t.Helper()
	m, err := NewManager(layout)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	m.clock = clock.Now
	m.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	return m
}

func testChecksums(data []byte) (sha256Hex, md5Hex, sha1Hex string) {
	h256 := sha256.Sum256(data)
	hMD5 := md5.Sum(data)
	h1 := sha1.Sum(data)
	return hex.EncodeToString(h256[:]), hex.EncodeToString(hMD5[:]), hex.EncodeToString(h1[:])
}

func writeFile(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func mustReadFile(t *testing.T, p string) []byte {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return data
}

func jsonFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatalf("readdir %s: %v", dir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

func partFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatalf("readdir %s: %v", dir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".part") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------- fake provider

type fakeFile struct {
	data  []byte
	etag  string
	isDir bool
}

type fakeProvider struct {
	mu    sync.Mutex
	files map[string]*fakeFile
	dirs  map[string]bool

	readHook   func(ctx context.Context, p string, offset, length int64) ([]byte, error, bool)
	statHook   func(ctx context.Context, p string) (model.RemoteFile, error, bool)
	uploadHook func(ctx context.Context, p string, attempt int) error

	readCalls     int
	readBytes     int64
	uploadCalls   int
	corruptUpload bool
	corruptRead   bool
}

func newFakeProvider() *fakeProvider {
	return &fakeProvider{
		files: map[string]*fakeFile{},
		dirs:  map[string]bool{"/": true},
	}
}

func (f *fakeProvider) putFile(p string, data []byte, etag string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[p] = &fakeFile{data: append([]byte(nil), data...), etag: etag}
}

func (f *fakeProvider) getFile(p string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[p]
	if !ok || file.isDir {
		return nil, false
	}
	return append([]byte(nil), file.data...), true
}

func (f *fakeProvider) Test(ctx context.Context) (string, error) { return "fake", nil }

func (f *fakeProvider) List(ctx context.Context, p string) ([]model.RemoteFile, error) {
	return nil, model.ErrNotSupported
}

func (f *fakeProvider) Stat(ctx context.Context, p string) (model.RemoteFile, error) {
	f.mu.Lock()
	hook := f.statHook
	f.mu.Unlock()
	if hook != nil {
		if rf, err, handled := hook(ctx, p); handled {
			return rf, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if p == "/" || f.dirs[p] {
		return model.RemoteFile{Name: path.Base(p), Path: p, IsDir: true}, nil
	}
	file, ok := f.files[p]
	if !ok {
		return model.RemoteFile{}, fmt.Errorf("%w: %s", model.ErrNotFound, p)
	}
	if file.isDir {
		return model.RemoteFile{Name: path.Base(p), Path: p, IsDir: true}, nil
	}
	return model.RemoteFile{Name: path.Base(p), Path: p, Size: int64(len(file.data)), ETag: file.etag}, nil
}

func (f *fakeProvider) ReadRange(ctx context.Context, p string, offset, length int64) ([]byte, error) {
	f.mu.Lock()
	hook := f.readHook
	f.mu.Unlock()
	if hook != nil {
		if data, err, handled := hook(ctx, p, offset, length); handled {
			f.mu.Lock()
			f.readCalls++
			if err == nil {
				f.readBytes += int64(len(data))
			}
			f.mu.Unlock()
			return data, err
		}
	}
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("%w: negative read range", model.ErrInvalidPath)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCalls++
	file, ok := f.files[p]
	if !ok {
		return nil, fmt.Errorf("%w: %s", model.ErrNotFound, p)
	}
	if file.isDir {
		return nil, fmt.Errorf("%w: %s", model.ErrNotFile, p)
	}
	if offset >= int64(len(file.data)) {
		return []byte{}, nil
	}
	end := offset + length
	if end > int64(len(file.data)) {
		end = int64(len(file.data))
	}
	out := append([]byte(nil), file.data[offset:end]...)
	if f.corruptRead && len(out) > 0 {
		out[0] ^= 0xff
	}
	f.readBytes += int64(len(out))
	return out, nil
}

func (f *fakeProvider) Upload(ctx context.Context, p string, r io.Reader, size int64, overwrite bool) error {
	f.mu.Lock()
	f.uploadCalls++
	attempt := f.uploadCalls
	hook := f.uploadHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, p, attempt); err != nil {
			return err
		}
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if int64(len(data)) != size {
		return fmt.Errorf("fake upload size mismatch: read %d want %d", len(data), size)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if existing, ok := f.files[p]; ok {
		if existing.isDir {
			return fmt.Errorf("%w: %s", model.ErrAlreadyExists, p)
		}
		if !overwrite {
			return fmt.Errorf("%w: %s", model.ErrAlreadyExists, p)
		}
	}
	stored := append([]byte(nil), data...)
	if f.corruptUpload && len(stored) > 0 {
		stored[0] ^= 0xff
	}
	sha, _, _ := testChecksums(data)
	f.files[p] = &fakeFile{data: stored, etag: "uploaded-" + sha[:16]}
	return nil
}

func (f *fakeProvider) Mkdir(ctx context.Context, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dirs[p] = true
	return nil
}

func (f *fakeProvider) Delete(ctx context.Context, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.files[p]; ok {
		delete(f.files, p)
		return nil
	}
	if f.dirs[p] {
		delete(f.dirs, p)
		return nil
	}
	return fmt.Errorf("%w: %s", model.ErrNotFound, p)
}

func (f *fakeProvider) Move(ctx context.Context, src, dst string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[src]
	if !ok {
		return fmt.Errorf("%w: %s", model.ErrNotFound, src)
	}
	f.files[dst] = file
	delete(f.files, src)
	return nil
}

func (f *fakeProvider) Copy(ctx context.Context, src, dst string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[src]
	if !ok {
		return fmt.Errorf("%w: %s", model.ErrNotFound, src)
	}
	f.files[dst] = &fakeFile{data: append([]byte(nil), file.data...), etag: file.etag}
	return nil
}

func (f *fakeProvider) Quota(ctx context.Context) (model.Quota, error) {
	return model.Quota{}, nil
}

func (f *fakeProvider) Search(ctx context.Context, p, query string, limit int) ([]model.RemoteFile, error) {
	return nil, model.ErrNotSupported
}

func (f *fakeProvider) Close() error { return nil }

// checksumFake adds ChecksumProvider to fakeProvider.
type checksumFake struct {
	*fakeProvider
	mu      sync.Mutex
	cs      providers.RemoteChecksum
	csErr   error
	csHook  func(ctx context.Context, p string) (providers.RemoteChecksum, error, bool)
	csCalls int
}

func (f *checksumFake) RemoteChecksum(ctx context.Context, p string) (providers.RemoteChecksum, error) {
	f.mu.Lock()
	f.csCalls++
	hook := f.csHook
	cs, csErr := f.cs, f.csErr
	f.mu.Unlock()
	if hook != nil {
		if got, err, handled := hook(ctx, p); handled {
			return got, err
		}
	}
	if csErr != nil {
		return providers.RemoteChecksum{}, csErr
	}
	return cs, nil
}

// resumableFake adds ResumableUploader multipart simulation to fakeProvider.
type resumableFake struct {
	*fakeProvider
	rmu sync.Mutex

	sessions         map[string]*fakeMultipartSession
	partSize         int64
	failAfterParts   int // -1 disabled; one-shot failure when partsDone reaches this
	failIntegrity    bool
	returnUnverified bool
	badResultMD5     bool

	resumableCalls  int
	checkpointsSeen [][]byte
	onProgressDones []int64
}

type fakeMultipartSession struct {
	bytes     []byte
	partsDone int
}

type fakeMultipartCheckpoint struct {
	UploadID string `json:"uploadId"`
	Parts    int    `json:"parts"`
}

func newResumableFake() *resumableFake {
	return &resumableFake{
		fakeProvider:   newFakeProvider(),
		sessions:       map[string]*fakeMultipartSession{},
		partSize:       4,
		failAfterParts: -1,
	}
}

func (f *resumableFake) ResumableUpload(ctx context.Context, src io.ReaderAt, opts providers.ResumableUploadOptions) (*providers.ResumableUploadResult, error) {
	f.rmu.Lock()
	f.resumableCalls++
	f.checkpointsSeen = append(f.checkpointsSeen, append([]byte(nil), opts.Checkpoint...))
	f.rmu.Unlock()

	var cp fakeMultipartCheckpoint
	resumed := false
	var sess *fakeMultipartSession
	var uploadID string
	if len(opts.Checkpoint) > 0 && json.Unmarshal(opts.Checkpoint, &cp) == nil && cp.UploadID != "" {
		f.rmu.Lock()
		sess = f.sessions[cp.UploadID]
		f.rmu.Unlock()
		if sess != nil {
			uploadID = cp.UploadID
			resumed = sess.partsDone > 0
		}
	}
	if sess == nil {
		f.rmu.Lock()
		uploadID = fmt.Sprintf("up-%d", len(f.sessions)+1)
		sess = &fakeMultipartSession{}
		f.sessions[uploadID] = sess
		f.rmu.Unlock()
	}

	partSize := f.partSize
	if partSize <= 0 {
		partSize = 4
	}
	totalParts := int((opts.Size + partSize - 1) / partSize)
	for {
		f.rmu.Lock()
		done := sess.partsDone
		fail := f.failAfterParts >= 0 && done >= f.failAfterParts
		if fail {
			f.failAfterParts = -1
		}
		f.rmu.Unlock()
		if done >= totalParts {
			break
		}
		if fail {
			return nil, errors.New("simulated multipart transport failure")
		}
		start := int64(done) * partSize
		n := partSize
		if remaining := opts.Size - start; remaining < n {
			n = remaining
		}
		buf := make([]byte, n)
		read, err := src.ReadAt(buf, start)
		if err != nil && !(err == io.EOF && int64(read) == n) {
			return nil, err
		}
		if int64(read) != n {
			return nil, fmt.Errorf("fake resumable short source read: %d of %d", read, n)
		}
		f.rmu.Lock()
		sess.bytes = append(sess.bytes, buf...)
		sess.partsDone++
		cpBytes, _ := json.Marshal(fakeMultipartCheckpoint{UploadID: uploadID, Parts: sess.partsDone})
		f.rmu.Unlock()
		if opts.OnCheckpoint != nil {
			if err := opts.OnCheckpoint(cpBytes); err != nil {
				return nil, err
			}
		}
		if opts.OnProgress != nil {
			f.rmu.Lock()
			uploaded := int64(len(sess.bytes))
			f.rmu.Unlock()
			opts.OnProgress(uploaded)
			f.rmu.Lock()
			f.onProgressDones = append(f.onProgressDones, uploaded)
			f.rmu.Unlock()
		}
	}

	f.rmu.Lock()
	uploaded := append([]byte(nil), sess.bytes...)
	f.rmu.Unlock()
	if int64(len(uploaded)) != opts.Size || sha256HexBytes(uploaded) != opts.SHA256 {
		return nil, integrityErr("fake multipart source checksum mismatch")
	}
	f.rmu.Lock()
	failIntegrity := f.failIntegrity
	unverified := f.returnUnverified
	badMD5 := f.badResultMD5
	f.rmu.Unlock()
	if failIntegrity {
		return nil, integrityErr("simulated provider integrity failure")
	}

	f.mu.Lock()
	if existing, ok := f.files[opts.Path]; ok {
		if existing.isDir || !opts.Overwrite {
			f.mu.Unlock()
			return nil, fmt.Errorf("%w: %s", model.ErrAlreadyExists, opts.Path)
		}
	}
	sha, md5Hex, _ := testChecksums(uploaded)
	f.files[opts.Path] = &fakeFile{data: uploaded, etag: "resumable-" + sha[:16]}
	f.mu.Unlock()
	f.rmu.Lock()
	delete(f.sessions, uploadID)
	f.rmu.Unlock()

	cs := providers.RemoteChecksum{Size: opts.Size, SHA256: sha, MD5: md5Hex}
	if badMD5 {
		cs.MD5 = strings.Repeat("0", 32)
	}
	return &providers.ResumableUploadResult{
		File:         model.RemoteFile{Name: path.Base(opts.Path), Path: opts.Path, Size: opts.Size, ETag: "resumable-" + sha[:16]},
		Verified:     !unverified,
		Verification: "size+sha256",
		Checksum:     cs,
		Resumed:      resumed,
	}, nil
}

// ensure interface assertions compile.
var (
	_ providers.Provider          = (*fakeProvider)(nil)
	_ providers.ChecksumProvider  = (*checksumFake)(nil)
	_ providers.ResumableUploader = (*resumableFake)(nil)
)
