package ops

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

type testEnv struct {
	eng       *Engine
	store     *config.Store
	layout    paths.Layout
	localRoot string
	acc       model.Account
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	root := t.TempDir()
	layout := paths.New(filepath.Join(root, "home"))
	localRoot := filepath.Join(root, "local")
	if err := os.MkdirAll(localRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := config.Open(layout)
	if err != nil {
		t.Fatalf("config.Open: %v", err)
	}
	acc, err := store.AddAccount("local", "Local", "Drive", map[string]string{"root": localRoot}, nil)
	if err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	eng, err := New(store)
	if err != nil {
		t.Fatalf("ops.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return &testEnv{eng: eng, store: store, layout: layout, localRoot: localRoot, acc: acc}
}

func (env *testEnv) writeLocal(t *testing.T, remotePath string, data []byte) {
	t.Helper()
	full := filepath.Join(env.localRoot, filepath.FromSlash(strings.TrimPrefix(remotePath, "/")))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (env *testEnv) readLocal(t *testing.T, remotePath string) []byte {
	t.Helper()
	full := filepath.Join(env.localRoot, filepath.FromSlash(strings.TrimPrefix(remotePath, "/")))
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("read local %s: %v", remotePath, err)
	}
	return data
}

func (env *testEnv) localExists(remotePath string) bool {
	_, err := os.Stat(filepath.Join(env.localRoot, filepath.FromSlash(strings.TrimPrefix(remotePath, "/"))))
	return err == nil
}

func encodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestListStatSearch(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.writeLocal(t, "/Docs/a.txt", []byte("hello"))
	env.writeLocal(t, "/Docs/b.txt", []byte("world"))

	entries, err := env.eng.List(ctx, "/")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Path != "/Drive" || entries[0].Name != "Drive" || !entries[0].IsDir {
		t.Fatalf("root list: %+v", entries)
	}
	children, err := env.eng.List(ctx, "/Drive")
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 1 || children[0].Name != "Docs" || !children[0].IsDir {
		t.Fatalf("drive list: %+v", children)
	}
	st, err := env.eng.Stat(ctx, "/Drive/Docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if st.IsDir || st.Size != 5 || st.Path != "/Drive/Docs/a.txt" || st.AccountID != env.acc.ID {
		t.Fatalf("stat: %+v", st)
	}
	found, err := env.eng.Search(ctx, "/Drive", "a.txt", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(found) != 1 || found[0].Path != "/Drive/Docs/a.txt" {
		t.Fatalf("search results: %+v", found)
	}
}

func TestOpenReadRangeCacheAndLeases(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	data := []byte("0123456789abcdefghij")
	env.writeLocal(t, "/Docs/data.bin", data)

	if _, err := env.eng.Open(ctx, "/", "r", "ui", "s1", "Alice"); err == nil {
		t.Fatal("opening root should fail")
	}
	if _, err := env.eng.Open(ctx, "/Drive/Docs", "r", "ui", "s1", "Alice"); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("opening dir should be ErrNotFile: %v", err)
	}
	if _, err := env.eng.Open(ctx, "/Drive/Docs/missing", "r", "ui", "s1", "Alice"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("opening missing should be ErrNotFound: %v", err)
	}
	if _, err := env.eng.Open(ctx, "/Drive/Docs/data.bin", "x", "ui", "s1", "Alice"); !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("bad mode: %v", err)
	}

	h, err := env.eng.Open(ctx, "/Drive//Docs/./data.bin", "r", "ui", "s1", "Alice")
	if err != nil {
		t.Fatalf("open read: %v", err)
	}
	if !strings.HasPrefix(h.ID, "h_") || h.Path != "/Drive/Docs/data.bin" || h.Mode != "r" || h.Size != int64(len(data)) || h.AccountID != env.acc.ID || h.LeaseID == "" || h.Dirty {
		t.Fatalf("unexpected handle: %+v", h)
	}
	if h.Version == "" {
		t.Fatal("handle version should be set")
	}
	leases := env.eng.Locks().List()
	if len(leases) != 1 || leases[0].Mode != "read" || leases[0].Path != "/Drive/Docs/data.bin" || leases[0].Owner != "Alice" || leases[0].Surface != "ui" {
		t.Fatalf("leases: %+v", leases)
	}
	got, err := env.eng.Read(ctx, h.ID, 5, 4)
	if err != nil || string(got) != "5678" {
		t.Fatalf("read range: %q %v", got, err)
	}
	got, err = env.eng.Read(ctx, h.ID, 18, 100)
	if err != nil || string(got) != "ij" {
		t.Fatalf("read tail: %q %v", got, err)
	}
	if _, err := env.eng.Read(ctx, h.ID, -1, 2); !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("negative offset: %v", err)
	}
	// Cached stream entry exists.
	st, err := env.eng.CacheStats(ctx)
	if err != nil || st.StreamBytes != int64(len(data)) {
		t.Fatalf("stream cache stats: %+v err=%v", st, err)
	}
	// Copy returned by Handle is independent.
	hc, err := env.eng.Handle(h.ID)
	if err != nil || hc.Path != h.Path {
		t.Fatalf("Handle lookup: %+v %v", hc, err)
	}
	hc.Size = 999
	if h2, _ := env.eng.Handle(h.ID); h2.Size != int64(len(data)) {
		t.Fatal("Handle should return a copy")
	}
	if err := env.eng.CloseHandle(ctx, h.ID); err != nil {
		t.Fatalf("close read handle: %v", err)
	}
	if len(env.eng.Locks().List()) != 0 {
		t.Fatal("lease not released on close")
	}
	if _, err := env.eng.Read(ctx, h.ID, 0, 1); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("read after close: %v", err)
	}
	if err := env.eng.CloseHandle(ctx, h.ID); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("double close: %v", err)
	}
}

func TestWriteHandleEditFlushPromoteAndAbort(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	p := "/Drive/Docs/edit.txt"
	env.writeLocal(t, "/Docs/edit.txt", []byte("hello world"))

	h, err := env.eng.Open(ctx, p, "w", "ui", "s1", "Alice")
	if err != nil {
		t.Fatalf("open write: %v", err)
	}
	if h.Mode != "w" || h.Size != 11 || h.LeaseID == "" || h.StagingID == "" || h.Dirty {
		t.Fatalf("open write handle: %+v", h)
	}
	// Write handle blocks foreign write but allows foreign read.
	if _, err := env.eng.Open(ctx, p, "w", "fuse", "s2", "Bob"); err == nil {
		t.Fatal("foreign write should be blocked")
	} else {
		var le *model.LockedError
		if !errors.As(err, &le) || !errors.Is(err, model.ErrLocked) || le.Holder != "Alice" || le.Surface != "ui" || le.Path != p {
			t.Fatalf("expected LockedError from Alice/ui: %v", err)
		}
	}
	rh, err := env.eng.Open(ctx, p, "r", "fuse", "s2", "Bob")
	if err != nil {
		t.Fatalf("foreign read during write should succeed: %v", err)
	}
	if err := env.eng.CloseHandle(ctx, rh.ID); err != nil {
		t.Fatal(err)
	}

	// Hydrated staging content is readable through the write handle.
	got, err := env.eng.Read(ctx, h.ID, 0, 5)
	if err != nil || string(got) != "hello" {
		t.Fatalf("write handle read hydrated: %q %v", got, err)
	}
	n, err := env.eng.Write(ctx, h.ID, 6, []byte("SkyFiles"))
	if err != nil || n != 8 {
		t.Fatalf("write: n=%d err=%v", n, err)
	}
	h2, _ := env.eng.Handle(h.ID)
	if h2.Size != 14 || !h2.Dirty {
		t.Fatalf("handle after write: %+v", h2)
	}
	got, err = env.eng.Read(ctx, h.ID, 6, 8)
	if err != nil || string(got) != "SkyFiles" {
		t.Fatalf("write handle read after write: %q %v", got, err)
	}
	if err := env.eng.CloseHandle(ctx, h.ID); err != nil {
		t.Fatalf("close write handle: %v", err)
	}
	if string(env.readLocal(t, "/Docs/edit.txt")) != "hello SkyFiles" {
		t.Fatalf("remote content after close: %q", env.readLocal(t, "/Docs/edit.txt"))
	}
	if len(env.eng.Locks().List()) != 0 {
		t.Fatal("lease should be released after close")
	}
	if len(env.eng.Cache().ListStaging()) != 0 {
		t.Fatal("staging should be gone after close")
	}
	// Remote now maps to a hot full cache entry; old stream hydration dropped.
	f, err := env.eng.Stat(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	ver := versionFor(f)
	if !env.eng.Cache().IsFull(env.acc.ID, p, ver) || env.eng.Cache().ClassOf(env.acc.ID, p, ver) != "hot" {
		t.Fatalf("expected hot full entry, class=%q full=%v", env.eng.Cache().ClassOf(env.acc.ID, p, ver), env.eng.Cache().IsFull(env.acc.ID, p, ver))
	}
	stats, _ := env.eng.CacheStats(ctx)
	if stats.HotBytes != 14 || stats.StreamBytes != 0 {
		t.Fatalf("cache stats after save: %+v", stats)
	}
	// Reopen reads the hot cached blob (reader would not be called because full blob exists).
	rh, err = env.eng.Open(ctx, p, "r", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	got, err = env.eng.Read(ctx, rh.ID, 0, 14)
	if err != nil || string(got) != "hello SkyFiles" {
		t.Fatalf("reopen hot read: %q %v", got, err)
	}
	_ = env.eng.CloseHandle(ctx, rh.ID)

	// Abort never uploads and cleans staging/lease.
	ah, err := env.eng.Open(ctx, p, "w", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.eng.Write(ctx, ah.ID, 0, []byte("ABORTED")); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.AbortHandle(ah.ID); err != nil {
		t.Fatalf("abort: %v", err)
	}
	if string(env.readLocal(t, "/Docs/edit.txt")) != "hello SkyFiles" {
		t.Fatal("abort must not upload")
	}
	if len(env.eng.Locks().List()) != 0 || len(env.eng.Cache().ListStaging()) != 0 {
		t.Fatal("abort should release lease and remove staging")
	}
	if _, err := env.eng.Handle(ah.ID); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("handle after abort: %v", err)
	}
}

func TestFlushAndWriteAfterFlush(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	p := "/Drive/Docs/flush.txt"
	env.writeLocal(t, "/Docs/flush.txt", []byte("abcdef"))

	h, err := env.eng.Open(ctx, p, "w", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.eng.Write(ctx, h.ID, 0, []byte("XY")); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Flush(ctx, h.ID); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if string(env.readLocal(t, "/Docs/flush.txt")) != "XYcdef" {
		t.Fatalf("after flush: %q", env.readLocal(t, "/Docs/flush.txt"))
	}
	h2, _ := env.eng.Handle(h.ID)
	if h2.Dirty || h2.StagingID != "" || h2.Version == h.Version {
		t.Fatalf("handle after flush: %+v oldVersion=%q", h2, h.Version)
	}
	if len(env.eng.Locks().List()) != 1 {
		t.Fatal("flush should keep handle/lease open")
	}
	// Writing again after flush allocates new staging rehydrated from saved state.
	if _, err := env.eng.Write(ctx, h.ID, 0, []byte("Q")); err != nil {
		t.Fatalf("write after flush: %v", err)
	}
	got, err := env.eng.Read(ctx, h.ID, 0, 6)
	if err != nil || string(got) != "QYcdef" {
		t.Fatalf("read after post-flush write: %q %v", got, err)
	}
	if err := env.eng.CloseHandle(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	if string(env.readLocal(t, "/Docs/flush.txt")) != "QYcdef" {
		t.Fatalf("after close: %q", env.readLocal(t, "/Docs/flush.txt"))
	}
	if len(env.eng.Cache().ListStaging()) != 0 {
		t.Fatal("staging leaked after post-flush write")
	}

	// Truncate shrink and extend.
	tp := "/Drive/Docs/trunc.txt"
	env.writeLocal(t, "/Docs/trunc.txt", []byte("abcdefghij"))
	th, err := env.eng.Open(ctx, tp, "w", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Truncate(ctx, th.ID, 4); err != nil {
		t.Fatal(err)
	}
	th2, _ := env.eng.Handle(th.ID)
	if th2.Size != 4 || !th2.Dirty {
		t.Fatalf("handle after truncate: %+v", th2)
	}
	if err := env.eng.CloseHandle(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	if string(env.readLocal(t, "/Docs/trunc.txt")) != "abcd" {
		t.Fatalf("truncated remote: %q", env.readLocal(t, "/Docs/trunc.txt"))
	}
	th, err = env.eng.Open(ctx, tp, "w", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Truncate(ctx, th.ID, 8); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.CloseHandle(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	if got := env.readLocal(t, "/Docs/trunc.txt"); len(got) != 8 || string(got[:4]) != "abcd" || !bytes.Equal(got[4:], make([]byte, 4)) {
		t.Fatalf("extended truncate remote: %v", got)
	}
}

func TestTruncateCreateAndCreateConflict(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(env.localRoot, "Docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := "/Drive/Docs/new.txt"
	h, err := env.eng.Create(ctx, p, "w", "fuse", "fuse1", "FUSE")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if h.Mode != "w" || !h.Dirty || h.Size != 0 || h.StagingID == "" || h.LeaseID == "" {
		t.Fatalf("create handle: %+v", h)
	}
	if _, err := env.eng.Write(ctx, h.ID, 0, []byte("brand new")); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.CloseHandle(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	if string(env.readLocal(t, "/Docs/new.txt")) != "brand new" {
		t.Fatalf("created remote: %q", env.readLocal(t, "/Docs/new.txt"))
	}
	if env.eng.Cache().ClassOf(env.acc.ID, p, versionForMust(t, env, p)) != "hot" {
		t.Fatal("new file should be hot cached")
	}
	if _, err := env.eng.Create(ctx, "/", "w", "fuse", "fuse1", "FUSE"); err == nil {
		t.Fatal("create root should fail")
	}
	if _, err := env.eng.Create(ctx, "/Drive/Docs", "w", "fuse", "fuse1", "FUSE"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("create over dir should be ErrAlreadyExists: %v", err)
	}
	// Create over an existing file truncates on save and detects external edits.
	ch, err := env.eng.Create(ctx, p, "w", "fuse", "fuse1", "FUSE")
	if err != nil {
		t.Fatalf("create existing: %v", err)
	}
	if _, err := env.eng.Write(ctx, ch.ID, 0, []byte("newer")); err != nil {
		t.Fatal(err)
	}
	// External modification triggers conflict on flush.
	env.writeLocal(t, "/Docs/new.txt", []byte("external-content"))
	err = env.eng.Flush(ctx, ch.ID)
	if err == nil || !errors.Is(err, model.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	var pe *model.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("expected PathError, got %T", err)
	}
	if string(env.readLocal(t, "/Docs/new.txt")) != "external-content" {
		t.Fatal("conflict must not overwrite remote")
	}
	// Handle remains dirty and lease held so caller can retry or abort.
	if hh, _ := env.eng.Handle(ch.ID); hh == nil || !hh.Dirty || hh.StagingID == "" {
		t.Fatalf("dirty handle lost after conflict: %+v", hh)
	}
	if len(env.eng.Locks().List()) != 1 {
		t.Fatal("lease should be kept after failed flush")
	}
	if err := env.eng.AbortHandle(ch.ID); err != nil {
		t.Fatal(err)
	}
	if len(env.eng.Locks().List()) != 0 || len(env.eng.Cache().ListStaging()) != 0 {
		t.Fatal("cleanup after aborted conflict failed")
	}
}

func versionForMust(t *testing.T, env *testEnv, p string) string {
	t.Helper()
	f, err := env.eng.Stat(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return versionFor(f)
}

func TestConflictOnFlush(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	p := "/Drive/Docs/conflict.txt"
	env.writeLocal(t, "/Docs/conflict.txt", []byte("original"))
	h, err := env.eng.Open(ctx, p, "w", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.eng.Write(ctx, h.ID, 0, []byte("edited!!")); err != nil {
		t.Fatal(err)
	}
	env.writeLocal(t, "/Docs/conflict.txt", []byte("external!"))
	err = env.eng.Flush(ctx, h.ID)
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("expected ErrConflict: %v", err)
	}
	var pe *model.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("expected PathError wrapping conflict, got %T", err)
	}
	if string(env.readLocal(t, "/Docs/conflict.txt")) != "external!" {
		t.Fatal("conflicting flush overwrote provider")
	}
	// CloseHandle also refuses and keeps the handle for retry.
	if err := env.eng.CloseHandle(ctx, h.ID); !errors.Is(err, model.ErrConflict) {
		t.Fatalf("CloseHandle conflict: %v", err)
	}
	if _, err := env.eng.Handle(h.ID); err != nil {
		t.Fatalf("handle should remain after failed close: %v", err)
	}
	if err := env.eng.AbortHandle(h.ID); err != nil {
		t.Fatal(err)
	}
}

func TestUploadPutMkdirDownloadAndErrors(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if err := env.eng.Mkdir(ctx, "/", "ui", "s1"); err == nil {
		t.Fatal("mkdir root should fail")
	}
	if err := env.eng.Mkdir(ctx, "/Drive/NewDir", "ui", "s1"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if !env.localExists("/NewDir") {
		t.Fatal("local dir not created")
	}
	up, err := env.eng.Upload(ctx, "/Drive/NewDir/up.txt", strings.NewReader("upload-data"), 11, false, "ui", "s1", "Alice")
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if up.Path != "/Drive/NewDir/up.txt" || up.IsDir || up.Size != 11 {
		t.Fatalf("upload result: %+v", up)
	}
	if string(env.readLocal(t, "/NewDir/up.txt")) != "upload-data" {
		t.Fatalf("uploaded content: %q", env.readLocal(t, "/NewDir/up.txt"))
	}
	if _, err := env.eng.Upload(ctx, "/Drive/NewDir/up.txt", strings.NewReader("x"), 1, false, "ui", "s1", "Alice"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("upload !overwrite: %v", err)
	}
	if _, err := env.eng.Upload(ctx, "/Drive/NewDir", strings.NewReader("x"), 1, true, "ui", "s1", "Alice"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("upload over dir: %v", err)
	}
	if _, err := env.eng.Put(ctx, "/Drive/NewDir/up.txt", strings.NewReader("replaced"), 8, true, "ui", "s1", "Alice"); err != nil {
		t.Fatalf("put overwrite: %v", err)
	}
	if string(env.readLocal(t, "/NewDir/up.txt")) != "replaced" {
		t.Fatal("put overwrite didn't update remote")
	}
	if _, err := env.eng.Upload(ctx, "/Drive/NewDir/other.txt", strings.NewReader("abc"), 3, false, "ui", "s1", "Alice"); err != nil {
		t.Fatalf("put new: %v", err)
	}
	if _, err := env.eng.Upload(ctx, "/Drive/Missing/x.txt", strings.NewReader("abc"), 3, false, "ui", "s1", "Alice"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("upload missing parent: %v", err)
	}
	if _, err := env.eng.Upload(ctx, "/", strings.NewReader("abc"), 3, true, "ui", "s1", "Alice"); !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("upload root: %v", err)
	}
	// Failed reader must clean up staging and lease.
	bad := io.MultiReader(strings.NewReader("partial"), errReader{})
	if _, err := env.eng.Upload(ctx, "/Drive/NewDir/bad.txt", bad, 0, false, "ui", "s1", "Alice"); err == nil {
		t.Fatal("expected reader error")
	}
	if len(env.eng.Cache().ListStaging()) != 0 || len(env.eng.Locks().List()) != 0 {
		t.Fatal("failed upload leaked staging or lease")
	}
	if _, err := env.eng.Upload(ctx, "/Drive/NewDir/bad.txt", strings.NewReader("ok"), 2, false, "fuse", "s2", "Bob"); err != nil {
		t.Fatalf("upload after failed reader should succeed: %v", err)
	}
	if env.localExists("/NewDir/bad.txt") == false {
		t.Fatal("recovered upload missing")
	}

	// Download through cache.
	var buf bytes.Buffer
	n, err := env.eng.Download(ctx, "/Drive/NewDir/up.txt", &buf, "ui", "s1")
	if err != nil || n != 8 || buf.String() != "replaced" {
		t.Fatalf("download: n=%d data=%q err=%v", n, buf.String(), err)
	}
	if len(env.eng.Locks().List()) != 0 {
		t.Fatal("download lease should be released")
	}
	if _, err := env.eng.Download(ctx, "/Drive/NewDir", &buf, "ui", "s1"); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("download dir: %v", err)
	}
	if _, err := env.eng.Download(ctx, "/Drive/NewDir/nope", &buf, "ui", "s1"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("download missing: %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestDeleteAndMoveLeases(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.writeLocal(t, "/Docs/folder/a.txt", []byte("a"))
	env.writeLocal(t, "/Docs/folder/sub/b.txt", []byte("b"))

	if err := env.eng.Delete(ctx, "/", "ui", "s1"); err == nil {
		t.Fatal("delete root should fail")
	}
	// Open a child in UI; FUSE cannot delete the folder recursively or the file.
	h, err := env.eng.Open(ctx, "/Drive/Docs/folder/sub/b.txt", "r", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Delete(ctx, "/Drive/Docs/folder", "fuse", "s2"); err == nil {
		t.Fatal("recursive delete should be blocked by child lease")
	} else {
		var le *model.LockedError
		if !errors.As(err, &le) || le.Path != "/Drive/Docs/folder/sub/b.txt" {
			t.Fatalf("expected child LockedError, got %v", err)
		}
	}
	if err := env.eng.Delete(ctx, "/Drive/Docs/folder/sub/b.txt", "fuse", "s2"); !errors.Is(err, model.ErrLocked) {
		t.Fatalf("delete exact should be locked: %v", err)
	}
	if err := env.eng.CloseHandle(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Delete(ctx, "/Drive/Docs/folder/sub/b.txt", "fuse", "s2"); err != nil {
		t.Fatalf("delete after close: %v", err)
	}
	if env.localExists("/Docs/folder/sub/b.txt") {
		t.Fatal("file not deleted")
	}

	// Rename a folder containing an open file is blocked; same session allowed.
	env.writeLocal(t, "/Docs/move/a.txt", []byte("m"))
	mh, err := env.eng.Open(ctx, "/Drive/Docs/move/a.txt", "r", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Move(ctx, "/Drive/Docs/move", "/Drive/Docs/moved", "fuse", "s2"); !errors.Is(err, model.ErrLocked) {
		t.Fatalf("move folder with foreign lease: %v", err)
	}
	if err := env.eng.Move(ctx, "/Drive/Docs/move", "/Drive/Docs/moved", "ui", "s1"); err != nil {
		t.Fatalf("same session move: %v", err)
	}
	if env.localExists("/Docs/move") || !env.localExists("/Docs/moved/a.txt") {
		t.Fatal("move result wrong")
	}
	if err := env.eng.CloseHandle(ctx, mh.ID); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Move(ctx, "/", "/Drive/x", "ui", "s1"); err == nil {
		t.Fatal("move root should fail")
	}
}

func TestCopyCrossAccountAndMove(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.writeLocal(t, "/Docs/src.txt", []byte("copy-me"))
	env.writeLocal(t, "/Docs/dir/one.txt", []byte("one"))
	env.writeLocal(t, "/Docs/dir/two.txt", []byte("two"))

	if err := env.eng.Copy(ctx, "/Drive/Docs/src.txt", "/Drive/Docs/copy.txt", "ui", "s1"); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if string(env.readLocal(t, "/Docs/copy.txt")) != "copy-me" {
		t.Fatal("same-account copy wrong")
	}
	if err := env.eng.Copy(ctx, "/Drive/Docs/src.txt", "/Drive/Docs/copy.txt", "ui", "s1"); !errors.Is(err, model.ErrAlreadyExists) {
		t.Fatalf("copy onto existing: %v", err)
	}
	// Copy blocked when destination has a foreign lease.
	ch, err := env.eng.Open(ctx, "/Drive/Docs/copy.txt", "r", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Copy(ctx, "/Drive/Docs/src.txt", "/Drive/Docs/copy.txt", "fuse", "s2"); !errors.Is(err, model.ErrLocked) {
		t.Fatalf("copy destination lock: %v", err)
	}
	_ = env.eng.CloseHandle(ctx, ch.ID)

	// Add second local account for cross-account operations.
	otherRoot := filepath.Join(t.TempDir(), "other")
	other, err := env.store.AddAccount("local", "Backup", "Backup", map[string]string{"root": otherRoot}, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.eng.Reload()
	if _, err := env.store.Account(other.ID); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Copy(ctx, "/Drive/Docs/src.txt", "/Backup/src.txt", "ui", "s1"); err != nil {
		t.Fatalf("cross copy file: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(otherRoot, "src.txt"))
	if err != nil || string(data) != "copy-me" {
		t.Fatalf("cross copy content: %q %v", data, err)
	}
	if err := env.eng.Copy(ctx, "/Drive/Docs/dir", "/Backup/dircopy", "ui", "s1"); err != nil {
		t.Fatalf("cross copy dir: %v", err)
	}
	for _, name := range []string{"one.txt", "two.txt"} {
		data, err := os.ReadFile(filepath.Join(otherRoot, "dircopy", name))
		if err != nil {
			t.Fatalf("cross copy dir %s: %v", name, err)
		}
		if string(data) != strings.TrimSuffix(name, ".txt") {
			t.Fatalf("unexpected %s content %q", name, data)
		}
	}
	if err := env.eng.Move(ctx, "/Drive/Docs/copy.txt", "/Backup/moved.txt", "ui", "s1"); err != nil {
		t.Fatalf("cross move: %v", err)
	}
	if env.localExists("/Docs/copy.txt") {
		t.Fatal("cross move should delete source")
	}
	data, err = os.ReadFile(filepath.Join(otherRoot, "moved.txt"))
	if err != nil || string(data) != "copy-me" {
		t.Fatalf("cross move dest: %q %v", data, err)
	}
}

func TestPinUnpinAndStats(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	p := "/Drive/Docs/pin.bin"
	payload := bytes.Repeat([]byte("p"), 128)
	env.writeLocal(t, "/Docs/pin.bin", payload)

	if err := env.eng.Pin(ctx, "/Drive/Docs", "ui", "s1"); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("pin dir: %v", err)
	}
	if err := env.eng.Pin(ctx, "/", "ui", "s1"); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("pin root: %v", err)
	}
	if err := env.eng.Pin(ctx, p, "ui", "s1"); err != nil {
		t.Fatalf("pin: %v", err)
	}
	if !env.eng.Pinned(p) {
		t.Fatal("Pinned should be true")
	}
	list := env.eng.ListPinned()
	if len(list) != 1 || list[0] != p {
		t.Fatalf("ListPinned: %v", list)
	}
	stats, err := env.eng.CacheStats(ctx)
	if err != nil || stats.PinnedBytes != int64(len(payload)) || stats.PinnedCount != 1 {
		t.Fatalf("pinned stats: %+v err=%v", stats, err)
	}
	// Verify the cached full blob serves reads without ever touching the provider.
	f, err := env.eng.Stat(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	ver := versionFor(f)
	got, err := env.eng.Cache().ReadRange(ctx, env.acc.ID, p, ver, 0, 128, func(int64, int64) ([]byte, error) {
		t.Fatal("reader should not be called for a pinned full blob")
		return nil, nil
	})
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("pinned cache read: len=%d err=%v", len(got), err)
	}
	if err := env.eng.Unpin(ctx, p); err != nil {
		t.Fatalf("unpin: %v", err)
	}
	if env.eng.Pinned(p) || len(env.eng.ListPinned()) != 0 {
		t.Fatal("file should be unpinned")
	}
	stats, _ = env.eng.CacheStats(ctx)
	if stats.PinnedBytes != 0 || stats.PinnedCount != 0 {
		t.Fatalf("stats after unpin: %+v", stats)
	}
	if err := env.eng.Unpin(ctx, "/Drive/Docs/nope"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("unpin missing: %v", err)
	}
}

func TestPinTooLarge(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.writeLocal(t, "/Docs/big.bin", bytes.Repeat([]byte("x"), 200))
	settings := env.store.Settings()
	settings.CacheLimitBytes = 100
	settings.ThumbnailLimitBytes = 50
	settings.MinFreeBytes = 0
	if _, err := env.store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	env.eng.Reload()
	if err := env.eng.Pin(ctx, "/Drive/Docs/big.bin", "ui", "s1"); !errors.Is(err, model.ErrInsufficientStorage) {
		t.Fatalf("expected ErrInsufficientStorage, got %v", err)
	}
	if len(env.eng.Cache().ListStaging()) != 0 {
		t.Fatal("failed pin leaked staging")
	}
}

func TestThumbnailCachingAndDisabled(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.writeLocal(t, "/Photos/pic.png", encodePNG(t, 320, 240))

	if !env.eng.Media().Available() {
		t.Skip("ffmpeg not available")
	}
	if _, _, err := env.eng.Thumbnail(ctx, "/Drive/Photos"); !errors.Is(err, model.ErrNotFile) {
		t.Fatalf("thumbnail dir: %v", err)
	}
	data, mime, err := env.eng.Thumbnail(ctx, "/Drive/Photos/pic.png")
	if err != nil {
		t.Fatalf("thumbnail: %v", err)
	}
	if len(data) == 0 || !strings.HasPrefix(mime, "image/") {
		t.Fatalf("bad thumbnail: len=%d mime=%q", len(data), mime)
	}
	// Magic should match mime.
	if mime == "image/webp" && !(len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP") {
		t.Fatalf("webp mime with bad magic")
	}
	stats, _ := env.eng.CacheStats(ctx)
	if stats.ThumbnailCount != 1 || stats.ThumbnailBytes != int64(len(data)) {
		t.Fatalf("thumbnail stats: %+v len=%d", stats, len(data))
	}
	// Concurrent calls share the cached/singleflight result.
	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, m, err := env.eng.Thumbnail(ctx, "/Drive/Photos/pic.png")
			if err != nil || len(d) == 0 || !strings.HasPrefix(m, "image/") {
				errCh <- errors.New("bad concurrent thumbnail")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	// Second call served from cache.
	data2, mime2, err := env.eng.Thumbnail(ctx, "/Drive/Photos/pic.png")
	if err != nil || !bytes.Equal(data, data2) || mime != mime2 {
		t.Fatalf("cached thumbnail mismatch: err=%v", err)
	}
	// ClearCache("thumbs") empties thumbnail cache.
	if err := env.eng.ClearCache("thumbs"); err != nil {
		t.Fatalf("clear thumbs: %v", err)
	}
	stats, _ = env.eng.CacheStats(ctx)
	if stats.ThumbnailCount != 0 {
		t.Fatalf("thumbnails not cleared: %+v", stats)
	}
	// Disabling thumbnails in settings yields ErrNotSupported.
	settings := env.store.Settings()
	settings.ThumbnailsEnabled = false
	if _, err := env.store.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	env.eng.Reload()
	if _, _, err := env.eng.Thumbnail(ctx, "/Drive/Photos/pic.png"); !errors.Is(err, model.ErrNotSupported) {
		t.Fatalf("disabled thumbnails: %v", err)
	}
}

func TestRecoverStagingAfterReopen(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	sid1, err := env.eng.Cache().CreateStaging(env.acc.ID, "/Drive/Docs/recover1.txt", "lease")
	if err != nil {
		t.Fatal(err)
	}
	sp1, _ := env.eng.Cache().StagingPath(sid1)
	if err := os.WriteFile(sp1, []byte("dirty-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Cache().UpdateStagingSize(sid1, 7); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	sid2, err := env.eng.Cache().CreateStaging(env.acc.ID, "/Drive/Docs/recover2.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	sp2, _ := env.eng.Cache().StagingPath(sid2)
	if err := os.WriteFile(sp2, []byte("dirty-22"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Cache().UpdateStagingSize(sid2, 8); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Close(); err != nil {
		t.Fatal(err)
	}
	eng2, err := New(env.store)
	if err != nil {
		t.Fatalf("reopen engine: %v", err)
	}
	defer eng2.Close()
	rec := eng2.RecoverStaging()
	if len(rec) != 2 {
		t.Fatalf("recovery list: %+v", rec)
	}
	if rec[0].StagingID != sid2 || rec[0].Path != "/Drive/Docs/recover2.txt" || rec[0].Size != 8 {
		t.Fatalf("recovery newest first: %+v", rec)
	}
	if rec[1].StagingID != sid1 || rec[1].Path != "/Drive/Docs/recover1.txt" || rec[1].Size != 7 || rec[1].ModifiedAt.IsZero() {
		t.Fatalf("recovery second: %+v", rec[1])
	}
	if err := eng2.DiscardRecovered(sid1); err != nil {
		t.Fatalf("discard recovered: %v", err)
	}
	if _, err := os.Stat(sp1); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("discarded staging part still exists")
	}
	rec = eng2.RecoverStaging()
	if len(rec) != 1 || rec[0].StagingID != sid2 {
		t.Fatalf("recovery after discard: %+v", rec)
	}
	// ctx is exercised through CacheStats too.
	if _, err := eng2.CacheStats(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestResolveScopeAndMountPath(t *testing.T) {
	env := newTestEnv(t)
	prefix, name, err := env.eng.ResolveScope("all")
	if err != nil || prefix != "" || name != "All clouds" {
		t.Fatalf("scope all: %q %q %v", prefix, name, err)
	}
	prefix, name, err = env.eng.ResolveScope(env.acc.ID)
	if err != nil || prefix != "/Drive" || name != "Local" {
		t.Fatalf("scope id: %q %q %v", prefix, name, err)
	}
	prefix, name, err = env.eng.ResolveScope("Drive")
	if err != nil || prefix != "/Drive" || name != "Local" {
		t.Fatalf("scope alias: %q %q %v", prefix, name, err)
	}
	if _, _, err := env.eng.ResolveScope("nope"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("unknown scope: %v", err)
	}
	cases := []struct {
		scope, fs, want string
	}{
		{"Drive", "/Docs", "/Drive/Docs"},
		{"Drive", "/", "/Drive"},
		{"Drive", "/a/../b", "/Drive/b"},
		{"all", "/Docs", "/Docs"},
		{"all", "/", "/"},
		{env.acc.ID, "/x/y", "/Drive/x/y"},
	}
	for _, c := range cases {
		got, err := env.eng.MountPath(c.scope, c.fs)
		if err != nil || got != c.want {
			t.Fatalf("MountPath(%q,%q) = %q, %v; want %q", c.scope, c.fs, got, err, c.want)
		}
	}
}

func TestEngineCloseFlushesDirtyHandles(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.writeLocal(t, "/Docs/close.txt", []byte("before"))
	h, err := env.eng.Open(ctx, "/Drive/Docs/close.txt", "w", "ui", "s1", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.eng.Write(ctx, h.ID, 0, []byte("after!")); err != nil {
		t.Fatal(err)
	}
	if err := env.eng.Close(); err != nil {
		t.Fatalf("Engine.Close: %v", err)
	}
	if string(env.readLocal(t, "/Docs/close.txt")) != "after!" {
		t.Fatalf("dirty handle not flushed on Close: %q", env.readLocal(t, "/Docs/close.txt"))
	}
	if len(env.eng.Locks().List()) != 0 {
		t.Fatal("leases should be released on Engine.Close")
	}
	if len(env.eng.Cache().ListStaging()) != 0 {
		t.Fatal("staging should be cleaned after successful flush on Close")
	}
}
