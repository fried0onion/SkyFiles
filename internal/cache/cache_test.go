package cache

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func newTestManager(t *testing.T, layout paths.Layout, lim Limits) *Manager {
	t.Helper()
	if lim.MinFreeBytes == 0 {
		lim.MinFreeBytes = 1
	}
	m, err := NewManager(layout, lim)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return m
}

func sliceReader(data []byte, calls *int) func(off, length int64) ([]byte, error) {
	return func(off, length int64) ([]byte, error) {
		if calls != nil {
			*calls++
		}
		if off < 0 || length < 0 {
			return nil, errors.New("bad range")
		}
		if off >= int64(len(data)) {
			return []byte{}, nil
		}
		end := off + length
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		out := make([]byte, end-off)
		copy(out, data[off:end])
		return out, nil
	}
}

func TestReadRangeCachesChunksAndFetchesMissingOnly(t *testing.T) {
	layout := paths.New(t.TempDir())
	m := newTestManager(t, layout, Limits{ContentBytes: 1 << 20, ThumbnailBytes: 1 << 20, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	defer m.Close()
	m.SetBlockSize(4)
	ctx := context.Background()
	data := []byte("abcdefghij")
	var calls int
	var offsets []int64
	reader := func(off, length int64) ([]byte, error) {
		calls++
		offsets = append(offsets, off)
		return sliceReader(data, nil)(off, length)
	}

	got, err := m.ReadRange(ctx, "acc", "/Drive/f.txt", "v1", 0, 10, reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(data) {
		t.Fatalf("got %q want %q", got, data)
	}
	if calls != 3 {
		t.Fatalf("calls = %d want 3 (%v)", calls, offsets)
	}
	if got[0] != 'a' || got[9] != 'j' {
		t.Fatal("bad content")
	}
	info, ok := m.EntryInfo("acc", "/Drive/f.txt", "v1")
	if !ok || info.Kind != "stream" || info.Class != "stream" || info.Size != 10 || info.Bytes != 10 {
		t.Fatalf("unexpected entry info: %+v ok=%v", info, ok)
	}
	// Second read is fully served from chunks.
	got, err = m.ReadRange(ctx, "acc", "/Drive/f.txt", "v1", 0, 10, reader)
	if err != nil || string(got) != string(data) {
		t.Fatalf("cached read: %q err=%v", got, err)
	}
	if calls != 3 {
		t.Fatalf("cached read fetched again: calls=%d", calls)
	}
	// Range spanning cached chunk boundary but not fetching.
	got, err = m.ReadRange(ctx, "acc", "/Drive/f.txt", "v1", 2, 5, reader)
	if err != nil || string(got) != "cdefg" {
		t.Fatalf("span read: %q err=%v", got, err)
	}
	if calls != 3 {
		t.Fatalf("span read fetched: calls=%d", calls)
	}
	// Read beyond EOF returns fewer bytes / empty.
	got, err = m.ReadRange(ctx, "acc", "/Drive/f.txt", "v1", 8, 100, reader)
	if err != nil || string(got) != "ij" {
		t.Fatalf("tail read: %q err=%v", got, err)
	}
	got, err = m.ReadRange(ctx, "acc", "/Drive/f.txt", "v1", 50, 10, reader)
	if err != nil || len(got) != 0 {
		t.Fatalf("beyond eof: %q err=%v", got, err)
	}

	// Fresh manager: only missing blocks are fetched.
	m2 := newTestManager(t, layout, Limits{ContentBytes: 1 << 20, ThumbnailBytes: 1 << 20, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	defer m2.Close()
	m2.SetBlockSize(4)
	var calls2 int
	var offs2 []int64
	reader2 := func(off, length int64) ([]byte, error) {
		calls2++
		offs2 = append(offs2, off)
		return sliceReader(data, nil)(off, length)
	}
	// Read middle of block 1 first.
	got, err = m2.ReadRange(ctx, "acc", "/Drive/mid.txt", "v1", 5, 2, reader2)
	if err != nil || string(got) != "fg" {
		t.Fatalf("mid read: %q err=%v", got, err)
	}
	if calls2 != 1 || len(offs2) != 1 || offs2[0] != 4 {
		t.Fatalf("mid fetch calls=%d offs=%v", calls2, offs2)
	}
	got, err = m2.ReadRange(ctx, "acc", "/Drive/mid.txt", "v1", 0, 5, reader2)
	if err != nil || string(got) != "abcde" {
		t.Fatalf("span missing: %q err=%v", got, err)
	}
	if calls2 != 2 || offs2[1] != 0 {
		t.Fatalf("expected only block 0 fetched, calls=%d offs=%v", calls2, offs2)
	}
	// Block 2 missing.
	got, err = m2.ReadRange(ctx, "acc", "/Drive/mid.txt", "v1", 8, 2, reader2)
	if err != nil || string(got) != "ij" {
		t.Fatalf("tail fetch: %q err=%v", got, err)
	}
	if calls2 != 3 || offs2[2] != 8 {
		t.Fatalf("expected block 2 fetched, calls=%d offs=%v", calls2, offs2)
	}
	if got := offsets; len(got) != 3 {
		t.Fatal("unexpected first reader offsets")
	}
}

func TestReadRangeClampingAndZeroLength(t *testing.T) {
	layout := paths.New(t.TempDir())
	m := newTestManager(t, layout, Limits{ContentBytes: 1 << 20, ThumbnailBytes: 1 << 20, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	defer m.Close()
	ctx := context.Background()
	if got, err := m.ReadRange(ctx, "acc", "/Drive/f", "", 0, 0, nil); err != nil || len(got) != 0 {
		t.Fatalf("zero length: %q %v", got, err)
	}
	if _, err := m.ReadRange(ctx, "acc", "/Drive/f", "", -1, 1, nil); err == nil || !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("negative offset: %v", err)
	}
	data := []byte("short")
	got, err := m.ReadRange(ctx, "acc", "/Drive/f", "", 0, 100, sliceReader(data, nil))
	if err != nil || string(got) != "short" {
		t.Fatalf("clamp eof: %q %v", got, err)
	}
	// Cached chunk read with nil reader proves no provider access happens.
	got, err = m.ReadRange(ctx, "acc", "/Drive/f", "", 1, 3, nil)
	if err != nil || string(got) != "hor" {
		t.Fatalf("nil reader cached: %q %v", got, err)
	}
}

func promoteHelper(t *testing.T, m *Manager, accountID, p, version, class string, data []byte) {
	t.Helper()
	sid, err := m.CreateStaging(accountID, p, "lease")
	if err != nil {
		t.Fatalf("CreateStaging: %v", err)
	}
	sp, err := m.StagingPath(sid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateStagingSize(sid, int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if err := m.PromoteStaging(sid, accountID, p, version, class, int64(len(data))); err != nil {
		t.Fatalf("PromoteStaging: %v", err)
	}
}

func TestPromoteStagingAndFullRead(t *testing.T) {
	layout := paths.New(t.TempDir())
	m := newTestManager(t, layout, Limits{ContentBytes: 1 << 20, ThumbnailBytes: 1 << 20, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	defer m.Close()
	ctx := context.Background()
	account, p, version := "acc", "/Drive/a.txt", "v1"

	// Seed stream chunks first for the same key so promotion must delete them.
	old := []byte("old-content")
	if _, err := m.ReadRange(ctx, account, p, version, 0, int64(len(old)), sliceReader(old, nil)); err != nil {
		t.Fatal(err)
	}
	if m.IsFull(account, p, version) {
		t.Fatal("should not be full yet")
	}

	sid, err := m.CreateStaging(account, p, "lease-1")
	if err != nil {
		t.Fatal(err)
	}
	srcPart, err := m.StagingPath(sid)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("hello world")
	if err := os.WriteFile(srcPart, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateStagingSize(sid, int64(len(data))); err != nil {
		t.Fatal(err)
	}
	stInfo, err := m.StageInfo(sid)
	if err != nil || stInfo.Size != int64(len(data)) || stInfo.AccountID != account || stInfo.Path != p {
		t.Fatalf("stage info: %+v err=%v", stInfo, err)
	}
	if m.StagingSize() != int64(len(data)) {
		t.Fatalf("StagingSize=%d", m.StagingSize())
	}
	beforeInfo, err := os.Stat(srcPart)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.PromoteStaging(sid, account, p, version, "hot", int64(len(data))); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if _, err := os.Stat(srcPart); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging part should be moved away: %v", err)
	}
	if len(m.ListStaging()) != 0 {
		t.Fatalf("staging record should be freed: %+v", m.ListStaging())
	}
	if _, err := m.StageInfo(sid); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("StageInfo after promote: %v", err)
	}
	if !m.IsFull(account, p, version) || m.ClassOf(account, p, version) != "hot" {
		t.Fatal("expected full hot entry")
	}
	info, ok := m.EntryInfo(account, p, version)
	if !ok || info.Kind != "full" || info.Class != "hot" || info.Size != int64(len(data)) || info.Bytes != int64(len(data)) {
		t.Fatalf("entry info: %+v ok=%v", info, ok)
	}
	if info.HotUntil.IsZero() || !info.HotUntil.After(time.Now()) {
		t.Fatalf("hot until not set: %v", info.HotUntil)
	}
	entries, err := os.ReadDir(filepath.Join(layout.Content, entryKey(account, p, version)))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "full" {
		t.Fatalf("old chunks not removed: %v", entries)
	}
	afterInfo, err := os.Stat(filepath.Join(layout.Content, entryKey(account, p, version), "full"))
	if err != nil {
		t.Fatal(err)
	}
	// SameFile identity proves a rename (not copy) on Unix. On Windows,
	// Go's os.Rename may degrade to MoveFileEx copy-allowed semantics and
	// file indices are not comparable through this harness, so only assert
	// identity off Windows; the content/staging-gone assertions still run.
	if runtime.GOOS != "windows" && !os.SameFile(beforeInfo, afterInfo) {
		t.Fatal("promotion copied the staging file instead of renaming it")
	}

	// Full blob serves ranges without invoking the reader.
	panicReader := func(off, length int64) ([]byte, error) {
		t.Fatalf("reader should not be called for full blob")
		return nil, nil
	}
	got, err := m.ReadRange(ctx, account, p, version, 0, 5, panicReader)
	if err != nil || string(got) != "hello" {
		t.Fatalf("full read: %q %v", got, err)
	}
	got, err = m.ReadRange(ctx, account, p, version, 6, 100, panicReader)
	if err != nil || string(got) != "world" {
		t.Fatalf("full tail: %q %v", got, err)
	}
	got, err = m.ReadRange(ctx, account, p, version, 11, 10, panicReader)
	if err != nil || len(got) != 0 {
		t.Fatalf("full eof: %q %v", got, err)
	}
	rc, size, ok, err := m.OpenFull(account, p, version)
	if err != nil || !ok || size != int64(len(data)) {
		t.Fatalf("OpenFull: size=%d ok=%v err=%v", size, ok, err)
	}
	all, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(all) != string(data) {
		t.Fatalf("OpenFull data: %q", all)
	}
	if rc, _, ok, _ := m.OpenFull(account, "/Drive/missing", version); ok || rc != nil {
		t.Fatal("missing OpenFull should be false")
	}
}

func TestPinUnpinAndBudgets(t *testing.T) {
	layout := paths.New(t.TempDir())
	m := newTestManager(t, layout, Limits{ContentBytes: 1000, ThumbnailBytes: 1000, MinFreeBytes: 1, HotRetentionDays: 2, ThumbnailsEnabled: true})
	defer m.Close()
	ctx := context.Background()
	account, p, v := "acc", "/Drive/pin.bin", "v1"
	// Chunks only: Pin should fail because full blob is required.
	if _, err := m.ReadRange(ctx, account, p, v, 0, 4, sliceReader([]byte("abcd"), nil)); err != nil {
		t.Fatal(err)
	}
	if err := m.Pin(account, p, v, 4); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Pin chunks-only should fail: %v", err)
	}
	// Promote full hot, then Pin preserves hot window and Unpin returns hot.
	promoteHelper(t, m, account, p, v, "hot", []byte("pinned-data"))
	if err := m.Pin(account, p, v, 11); err != nil {
		t.Fatalf("Pin: %v", err)
	}
	if !m.Pinned(account, p, v) || m.ClassOf(account, p, v) != "pinned" {
		t.Fatal("expected pinned")
	}
	if err := m.EnforceBudget(time.Now()); err != nil {
		t.Fatalf("EnforceBudget with pinned: %v", err)
	}
	if !m.Pinned(account, p, v) {
		t.Fatal("pinned evicted")
	}
	list := m.ListPinned()
	if len(list) != 1 || list[0].Path != p || list[0].AccountID != account {
		t.Fatalf("ListPinned: %+v", list)
	}
	if err := m.Unpin(account, p, v); err != nil {
		t.Fatalf("Unpin: %v", err)
	}
	if m.Pinned(account, p, v) || m.ClassOf(account, p, v) != "hot" {
		t.Fatalf("expected hot after unpin, got %q", m.ClassOf(account, p, v))
	}
	if len(m.ListPinned()) != 0 {
		t.Fatal("pinned list should be empty")
	}
	if err := m.Unpin(account, p, v); err != nil {
		t.Fatal(err)
	}
	if err := m.Unpin("acc", "/Drive/none", "x"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("Unpin missing: %v", err)
	}
}

func TestEnforceBudgetEvictionPriority(t *testing.T) {
	layout := paths.New(t.TempDir())
	m := newTestManager(t, layout, Limits{ContentBytes: 1000, ThumbnailBytes: 1000, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	defer m.Close()
	ctx := context.Background()
	account := "acc"

	// Pinned entry: never auto-evicted.
	promoteHelper(t, m, account, "/Drive/pinned", "v1", "pinned", bytes.Repeat([]byte("p"), 20))

	// Stream probation entry, then protected entry (second access).
	if _, err := m.ReadRange(ctx, account, "/Drive/stream-prob", "v1", 0, 20, sliceReader(bytes.Repeat([]byte("a"), 20), nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadRange(ctx, account, "/Drive/stream-prot", "v1", 0, 20, sliceReader(bytes.Repeat([]byte("b"), 20), nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadRange(ctx, account, "/Drive/stream-prot", "v1", 0, 20, nil); err != nil {
		t.Fatal(err)
	}
	if info, _ := m.EntryInfo(account, "/Drive/stream-prot", "v1"); info.AccessCount < 2 {
		t.Fatalf("stream-prot access count=%d", info.AccessCount)
	}
	// Two hot entries.
	promoteHelper(t, m, account, "/Drive/hot-old", "v1", "hot", bytes.Repeat([]byte("c"), 20))
	promoteHelper(t, m, account, "/Drive/hot-new", "v1", "hot", bytes.Repeat([]byte("d"), 20))
	totalBefore := m.Stats(time.Now()).ContentBytes
	if totalBefore != 100 {
		t.Fatalf("total before = %d want 100", totalBefore)
	}

	// Lower limit to 90 and read a new 30-byte stream entry => over by 30;
	// probation stream must be evicted first, hot/pinned stay.
	m.SetLimits(Limits{ContentBytes: 110, ThumbnailBytes: 1000, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	if _, err := m.ReadRange(ctx, account, "/Drive/new-stream", "v1", 0, 30, sliceReader(bytes.Repeat([]byte("e"), 30), nil)); err != nil {
		t.Fatal(err)
	}
	if m.ClassOf(account, "/Drive/stream-prob", "v1") != "" {
		t.Fatal("probation stream should have been evicted first")
	}
	for _, p := range []string{"/Drive/pinned", "/Drive/stream-prot", "/Drive/hot-old", "/Drive/hot-new", "/Drive/new-stream"} {
		if m.ClassOf(account, p, "v1") == "" {
			t.Fatalf("%s should still be cached", p)
		}
	}
	// Promote new-stream to protected (second access), then add another stream
	// entry: a protected stream must be evicted before hot entries.
	if _, err := m.ReadRange(ctx, account, "/Drive/new-stream", "v1", 0, 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadRange(ctx, account, "/Drive/new-stream2", "v1", 0, 20, sliceReader(bytes.Repeat([]byte("f"), 20), nil)); err != nil {
		t.Fatal(err)
	}
	if m.ClassOf(account, "/Drive/stream-prot", "v1") != "" {
		t.Fatal("protected stream should be evicted before hot")
	}
	if m.ClassOf(account, "/Drive/hot-old", "v1") == "" || m.ClassOf(account, "/Drive/hot-new", "v1") == "" {
		t.Fatal("hot entries should survive stream eviction")
	}
}

func TestEnforceBudgetExpiredAndFreshHot(t *testing.T) {
	layout := paths.New(t.TempDir())
	m := newTestManager(t, layout, Limits{ContentBytes: 1000, ThumbnailBytes: 1000, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	defer m.Close()
	account := "acc"
	promoteHelper(t, m, account, "/Drive/expired", "v1", "hot", bytes.Repeat([]byte("x"), 20))
	promoteHelper(t, m, account, "/Drive/fresh-old", "v1", "hot", bytes.Repeat([]byte("y"), 20))
	promoteHelper(t, m, account, "/Drive/fresh-new", "v1", "hot", bytes.Repeat([]byte("z"), 20))
	now := time.Now()

	m.mu.Lock()
	kExp := entryKey(account, "/Drive/expired", "v1")
	kOld := entryKey(account, "/Drive/fresh-old", "v1")
	kNew := entryKey(account, "/Drive/fresh-new", "v1")
	m.entries[kExp].HotUntil = now.Add(-time.Hour)
	m.entries[kExp].LastAccess = now.Add(-3 * time.Hour)
	m.entries[kOld].HotUntil = now.Add(48 * time.Hour)
	m.entries[kOld].LastAccess = now.Add(-2 * time.Hour)
	m.entries[kNew].HotUntil = now.Add(48 * time.Hour)
	m.entries[kNew].LastAccess = now.Add(-time.Hour)
	m.mu.Unlock()

	// Budget 45: expired hot evicted, fresh hot stays.
	m.SetLimits(Limits{ContentBytes: 45, ThumbnailBytes: 1000, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	if err := m.EnforceBudget(now); err != nil {
		t.Fatalf("EnforceBudget 45: %v", err)
	}
	if m.ClassOf(account, "/Drive/expired", "v1") != "" {
		t.Fatal("expired hot should be evicted before fresh hot")
	}
	if m.ClassOf(account, "/Drive/fresh-old", "v1") == "" || m.ClassOf(account, "/Drive/fresh-new", "v1") == "" {
		t.Fatal("fresh hot should remain at budget 45")
	}

	// Budget 25: oldest fresh hot evicted, newest protected remains.
	m.SetLimits(Limits{ContentBytes: 25, ThumbnailBytes: 1000, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	if err := m.EnforceBudget(now); err != nil {
		t.Fatalf("EnforceBudget 25: %v", err)
	}
	if m.ClassOf(account, "/Drive/fresh-old", "v1") != "" {
		t.Fatal("oldest fresh hot should be evicted")
	}
	if m.ClassOf(account, "/Drive/fresh-new", "v1") == "" {
		t.Fatal("most recent fresh hot should be protected")
	}

	// Budget 10: only protected fresh hot remains and cannot be evicted.
	m.SetLimits(Limits{ContentBytes: 10, ThumbnailBytes: 1000, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	err := m.EnforceBudget(now)
	if !errors.Is(err, model.ErrInsufficientStorage) {
		t.Fatalf("expected ErrInsufficientStorage, got %v", err)
	}
	if m.ClassOf(account, "/Drive/fresh-new", "v1") == "" {
		t.Fatal("protected fresh hot should not be evicted")
	}
}

func TestFreeSpacePressureEvicts(t *testing.T) {
	layout := paths.New(t.TempDir())
	m := newTestManager(t, layout, Limits{ContentBytes: 1000, ThumbnailBytes: 1000, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true})
	defer m.Close()
	ctx := context.Background()
	promoteHelper(t, m, "acc", "/Drive/h1", "v1", "hot", bytes.Repeat([]byte("a"), 20))
	promoteHelper(t, m, "acc", "/Drive/h2", "v1", "hot", bytes.Repeat([]byte("b"), 20))
	if _, err := m.ReadRange(ctx, "acc", "/Drive/s1", "v1", 0, 20, sliceReader(bytes.Repeat([]byte("c"), 20), nil)); err != nil {
		t.Fatal(err)
	}
	orig := freeBytesFn
	freeBytesFn = func(string) (int64, error) { return 10, nil }
	defer func() { freeBytesFn = orig }()
	m.SetLimits(Limits{ContentBytes: 1000, ThumbnailBytes: 1000, MinFreeBytes: 100, HotRetentionDays: 14, ThumbnailsEnabled: true})
	err := m.EnforceBudget(time.Now())
	if !errors.Is(err, model.ErrInsufficientStorage) {
		t.Fatalf("expected ErrInsufficientStorage under unsatisfiable free space, got %v", err)
	}
	// All evictable entries were removed; the protected newest hot stays.
	if m.ClassOf("acc", "/Drive/s1", "v1") != "" || m.ClassOf("acc", "/Drive/h1", "v1") != "" {
		t.Fatal("evictable entries should have been removed under free-space pressure")
	}
	if m.ClassOf("acc", "/Drive/h2", "v1") == "" {
		t.Fatal("protected newest hot should remain")
	}
}

func TestStagingRecoveryAndPersistence(t *testing.T) {
	layout := paths.New(t.TempDir())
	lim := Limits{ContentBytes: 1 << 20, ThumbnailBytes: 1 << 20, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true}
	m := newTestManager(t, layout, lim)
	ctx := context.Background()
	// Content entries: stream, hot, pinned.
	if _, err := m.ReadRange(ctx, "acc", "/Drive/stream", "v1", 0, 6, sliceReader([]byte("stream"), nil)); err != nil {
		t.Fatal(err)
	}
	promoteHelper(t, m, "acc", "/Drive/hot", "v1", "hot", []byte("hot-data"))
	promoteHelper(t, m, "acc", "/Drive/pinned", "v1", "pinned", []byte("pinned-data"))
	if _, err := m.PutThumbnail("acc", "/Drive/hot", "v1", []byte("thumbbytes"), "webp"); err != nil {
		t.Fatal(err)
	}
	sid, err := m.CreateStaging("acc", "/Drive/dirty.txt", "lease-9")
	if err != nil {
		t.Fatal(err)
	}
	sp, _ := m.StagingPath(sid)
	if err := os.WriteFile(sp, []byte("dirty!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateStagingSize(sid, 6); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	m2 := newTestManager(t, layout, lim)
	if m2.ClassOf("acc", "/Drive/stream", "v1") != "stream" || !m2.IsFull("acc", "/Drive/hot", "v1") || !m2.Pinned("acc", "/Drive/pinned", "v1") {
		t.Fatalf("entries not restored: stream=%q hotFull=%v pinned=%v", m2.ClassOf("acc", "/Drive/stream", "v1"), m2.IsFull("acc", "/Drive/hot", "v1"), m2.Pinned("acc", "/Drive/pinned", "v1"))
	}
	got, err := m2.ReadRange(ctx, "acc", "/Drive/stream", "v1", 0, 6, nil)
	if err != nil || string(got) != "stream" {
		t.Fatalf("stream chunks not restored: %q %v", got, err)
	}
	got, err = m2.ReadRange(ctx, "acc", "/Drive/hot", "v1", 0, 8, nil)
	if err != nil || string(got) != "hot-data" {
		t.Fatalf("hot blob not restored: %q %v", got, err)
	}
	if data, ok := m2.ThumbnailData("acc", "/Drive/hot", "v1"); !ok || string(data) != "thumbbytes" {
		t.Fatalf("thumbnail not restored: %q ok=%v", data, ok)
	}
	list := m2.ListStaging()
	if len(list) != 1 || list[0].ID != sid || list[0].Size != 6 || list[0].AccountID != "acc" || list[0].Path != "/Drive/dirty.txt" {
		t.Fatalf("staging not recovered: %+v", list)
	}
	if m2.StagingSize() != 6 {
		t.Fatalf("StagingSize=%d", m2.StagingSize())
	}
	if err := m2.DiscardStaging(sid); err != nil {
		t.Fatal(err)
	}
	if len(m2.ListStaging()) != 0 {
		t.Fatal("discarded staging still listed")
	}
	if _, err := os.Stat(sp); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging part should be removed")
	}
	// Discard is idempotent; invalid ids are rejected.
	if err := m2.DiscardStaging("stg_missing"); err != nil {
		t.Fatalf("idempotent discard: %v", err)
	}
	if err := m2.DiscardStaging("../evil"); !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("path traversal id: %v", err)
	}
	// Staging metadata-only size update.
	id2, err := m2.CreateStaging("acc", "/Drive/meta.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m2.UpdateStagingSize(id2, 42); err != nil {
		t.Fatal(err)
	}
	info, err := m2.StageInfo(id2)
	if err != nil || info.Size != 42 {
		t.Fatalf("StageInfo meta size: %+v %v", info, err)
	}
	if err := m2.Close(); err != nil {
		t.Fatal(err)
	}

	// Orphan .part file (crash before metadata write) is adopted, and a corrupt
	// index is tolerated.
	orphan := filepath.Join(layout.Staging, "orphan1.part")
	if err := os.WriteFile(orphan, []byte("xyz"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(layout.State, "cache-index.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	m3 := newTestManager(t, layout, lim)
	defer m3.Close()
	found := false
	for _, st := range m3.ListStaging() {
		if st.ID == "orphan1" && st.Size == 3 {
			found = true
		}
	}
	if !found {
		t.Fatalf("orphan staging not adopted: %+v", m3.ListStaging())
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatalf("orphan dirty staging must not be deleted: %v", err)
	}
}

func TestThumbnailSeparateBudgetAndSegmentedLRU(t *testing.T) {
	layout := paths.New(t.TempDir())
	lim := Limits{ContentBytes: 1000, ThumbnailBytes: 30, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true}
	m := newTestManager(t, layout, lim)
	defer m.Close()
	// A content entry must be unaffected by thumbnail eviction.
	promoteHelper(t, m, "acc", "/Drive/content", "v1", "hot", bytes.Repeat([]byte("c"), 50))

	thumb := bytes.Repeat([]byte("t"), 10)
	pA, err := m.PutThumbnail("acc", "/Drive/A", "v1", thumb, "webp")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(pA) != layout.Thumbs || !strings.HasSuffix(pA, ".webp") {
		t.Fatalf("unexpected thumb path: %s", pA)
	}
	if _, err := m.PutThumbnail("acc", "/Drive/B", "v1", thumb, "webp"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PutThumbnail("acc", "/Drive/C", "v1", thumb, "jpg"); err != nil {
		t.Fatal(err)
	}
	// Touch A so it becomes protected (accessCount >= 2).
	if data, ok := m.ThumbnailData("acc", "/Drive/A", "v1"); !ok || len(data) != 10 {
		t.Fatalf("ThumbnailData A: ok=%v len=%d", ok, len(data))
	}
	if p, ok := m.ThumbnailPath("acc", "/Drive/C", "v1"); !ok || !strings.HasSuffix(p, ".jpg") {
		t.Fatalf("ThumbnailPath C: %q %v", p, ok)
	}
	// Inserting D requires evicting one probationary thumbnail (B oldest).
	if _, err := m.PutThumbnail("acc", "/Drive/D", "v1", thumb, "webp"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.ThumbnailData("acc", "/Drive/A", "v1"); !ok {
		t.Fatal("protected thumbnail A should survive")
	}
	if _, ok := m.ThumbnailData("acc", "/Drive/B", "v1"); ok {
		t.Fatal("oldest probationary thumbnail B should have been evicted")
	}
	stats := m.Stats(time.Now())
	if stats.ThumbnailCount != 3 || stats.ThumbnailBytes != 30 {
		t.Fatalf("thumb stats: count=%d bytes=%d", stats.ThumbnailCount, stats.ThumbnailBytes)
	}
	if m.ClassOf("acc", "/Drive/content", "v1") != "hot" {
		t.Fatal("content entry affected by thumbnail budget")
	}
	// Thumbnail that alone exceeds budget fails.
	if _, err := m.PutThumbnail("acc", "/Drive/too-big", "v1", bytes.Repeat([]byte("x"), 31), "jpg"); !errors.Is(err, model.ErrInsufficientStorage) {
		t.Fatalf("oversized thumbnail: %v", err)
	}
	// Persistence across reopen.
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m2 := newTestManager(t, layout, lim)
	defer m2.Close()
	if data, ok := m2.ThumbnailData("acc", "/Drive/A", "v1"); !ok || len(data) != 10 {
		t.Fatalf("thumb not persisted: ok=%v len=%d", ok, len(data))
	}
}

func TestClearBehavior(t *testing.T) {
	layout := paths.New(t.TempDir())
	lim := Limits{ContentBytes: 1000, ThumbnailBytes: 100, MinFreeBytes: 1, HotRetentionDays: 14, ThumbnailsEnabled: true}
	m := newTestManager(t, layout, lim)
	defer m.Close()
	ctx := context.Background()
	promoteHelper(t, m, "acc", "/Drive/pinned", "v1", "pinned", []byte("pin"))
	promoteHelper(t, m, "acc", "/Drive/hot", "v1", "hot", []byte("hot"))
	if _, err := m.ReadRange(ctx, "acc", "/Drive/stream", "v1", 0, 6, sliceReader([]byte("stream"), nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PutThumbnail("acc", "/Drive/hot", "v1", []byte("thumb"), "webp"); err != nil {
		t.Fatal(err)
	}
	sid, err := m.CreateStaging("acc", "/Drive/dirty", "")
	if err != nil {
		t.Fatal(err)
	}
	sp, _ := m.StagingPath(sid)
	if err := os.WriteFile(sp, []byte("dirty"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateStagingSize(sid, 5); err != nil {
		t.Fatal(err)
	}

	if err := m.Clear("content"); err != nil {
		t.Fatal(err)
	}
	if m.ClassOf("acc", "/Drive/hot", "v1") != "" || m.ClassOf("acc", "/Drive/stream", "v1") != "" {
		t.Fatal("content clear should remove hot and stream")
	}
	if !m.Pinned("acc", "/Drive/pinned", "v1") {
		t.Fatal("content clear must keep pinned")
	}
	if _, ok := m.ThumbnailData("acc", "/Drive/hot", "v1"); !ok {
		t.Fatal("content clear must keep thumbnails")
	}
	if len(m.ListStaging()) != 1 {
		t.Fatal("content clear must keep dirty staging")
	}

	if err := m.Clear("thumbs"); err != nil {
		t.Fatal(err)
	}
	stats := m.Stats(time.Now())
	if stats.ThumbnailCount != 0 || stats.ThumbnailBytes != 0 {
		t.Fatalf("thumbs cleart: %+v", stats)
	}
	if !m.Pinned("acc", "/Drive/pinned", "v1") || len(m.ListStaging()) != 1 {
		t.Fatal("thumbs clear must keep pinned and staging")
	}
	// Thumbs directory should be empty.
	des, _ := os.ReadDir(layout.Thumbs)
	if len(des) != 0 {
		t.Fatalf("thumbs dir not empty: %v", des)
	}

	// Recreate hot/thumb then Clear("all").
	promoteHelper(t, m, "acc", "/Drive/hot2", "v1", "hot", []byte("hot2"))
	if _, err := m.PutThumbnail("acc", "/Drive/hot2", "v1", []byte("thumb"), "webp"); err != nil {
		t.Fatal(err)
	}
	if err := m.Clear("all"); err != nil {
		t.Fatal(err)
	}
	if m.ClassOf("acc", "/Drive/hot2", "v1") != "" || m.ClassOf("acc", "/Drive/pinned", "v1") != "pinned" {
		t.Fatal("clear all should keep only pinned content")
	}
	if _, ok := m.ThumbnailData("acc", "/Drive/hot2", "v1"); ok {
		t.Fatal("clear all should remove thumbs")
	}
	if len(m.ListStaging()) != 1 {
		t.Fatal("clear all must keep dirty staging")
	}
	if err := m.Clear("bogus"); !errors.Is(err, model.ErrInvalidPath) {
		t.Fatalf("unknown clear kind: %v", err)
	}
}

func TestDefaultsAndDropEntry(t *testing.T) {
	layout := paths.New(t.TempDir())
	m, err := NewManager(layout, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	lim := m.Limits()
	if lim.ContentBytes != 10*GiB || lim.ThumbnailBytes != GiB || lim.MinFreeBytes != 2*GiB || lim.HotRetentionDays != 14 || !lim.ThumbnailsEnabled {
		t.Fatalf("unexpected defaults: %+v", lim)
	}
	m.SetLimits(Limits{ContentBytes: lim.ContentBytes, ThumbnailBytes: lim.ThumbnailBytes, MinFreeBytes: 1, HotRetentionDays: lim.HotRetentionDays, ThumbnailsEnabled: lim.ThumbnailsEnabled})
	if _, err := m.PutThumbnail("acc", "/Drive/a", "v", []byte("x"), "webp"); err != nil {
		t.Fatalf("default thumbnail put: %v", err)
	}
	// DropEntry removes content + thumbnail for one version only.
	promoteHelper(t, m, "acc", "/Drive/x", "v1", "pinned", []byte("one"))
	promoteHelper(t, m, "acc", "/Drive/x", "v2", "pinned", []byte("two"))
	if err := m.DropEntry("acc", "/Drive/x", "v1"); err != nil {
		t.Fatal(err)
	}
	if m.Pinned("acc", "/Drive/x", "v1") || !m.Pinned("acc", "/Drive/x", "v2") {
		t.Fatal("DropEntry should remove exactly one version")
	}
	// Stats reflects files and limits.
	stats := m.Stats(time.Now())
	if stats.CacheLimitBytes != lim.ContentBytes || stats.ThumbnailLimitBytes != lim.ThumbnailBytes || stats.PinnedBytes != 3 {
		t.Fatalf("stats: %+v", stats)
	}
}
